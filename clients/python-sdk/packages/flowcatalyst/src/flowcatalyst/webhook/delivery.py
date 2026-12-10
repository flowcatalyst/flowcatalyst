"""The delivery envelope: what the platform POSTs to a subscription endpoint.

Unless the subscription is *data-only*, the body is a JSON object::

    {
      "id": "0J0QNBQ5D4XKA",              # the dispatch job id; the same on every retry
      "type": "orders:sales:order:placed",  # the event type code
      "attemptNumber": 1,                   # 1 on the first delivery
      "time": "2026-03-14T09:30:00.000Z",
      "dataContentType": "application/json",
      "source": "orders:sales",
      "subject": "sales.order.ord_1",
      "correlationId": "...",
      "messageGroup": "sales:order:ord_1",
      "clientId": "clt_0HZXEQ5Y8JY5Z",
      "clientCode": "acme",                 # only present together with clientId
      "contextData": [{"key": "...", "value": "..."}],  # the event's context data
      "data": {...}                         # any JSON value
    }

``id``, ``type`` and ``attemptNumber`` are always present; every other member is optional and,
when absent, is *absent* rather than null (``null`` is accepted as absent). ``id`` is the
idempotency key: it does not change between retries, so a handler that has already processed it
should answer 2xx without doing the work again. ``data`` is absent when the job has no payload,
and is a JSON string holding the payload when the stored payload was not valid JSON.
``contextData`` is the event's context data (for a dispatch job created directly, the job's
metadata) in the order the producer gave it; it is absent when there is none, and from a platform
older than 2026-12-10, and :attr:`Delivery.context_data` is then empty.

**A data-only subscription's body is the raw payload with no envelope at all**, so
:func:`parse_delivery` is not for it: read the body as your own payload type instead.

Verify the signature (:func:`flowcatalyst.webhook.verify_delivery_signature`) over the raw bytes
*before* parsing them.
"""

from __future__ import annotations

import json
from datetime import datetime
from typing import Any, Generic, TypeVar, cast, overload

from pydantic import (
    BaseModel,
    ConfigDict,
    Field,
    SerializerFunctionWrapHandler,
    TypeAdapter,
    ValidationError,
    field_validator,
    model_serializer,
)
from pydantic.alias_generators import to_camel

__all__ = ["ContextEntry", "Delivery", "DeliveryParseError", "parse_delivery"]

T = TypeVar("T")


class DeliveryParseError(ValueError):
    """The body is not a valid delivery envelope; ``str(err)`` says why.

    Raised in place of any ``json`` or pydantic exception. It is a ``ValueError``.
    """

    def __init__(self, message: str) -> None:
        super().__init__(message)
        self.message = message


class ContextEntry(BaseModel):
    """One key/value entry of a delivery's context data."""

    model_config = ConfigDict(extra="ignore", frozen=True)

    key: str = Field(strict=True)
    value: str = Field(strict=True)


class Delivery(BaseModel, Generic[T]):
    """A parsed delivery envelope. Attributes are snake_case; the wire names are camelCase.

    Unknown members are ignored, so a platform that adds a member does not break the receiver.
    """

    model_config = ConfigDict(
        alias_generator=to_camel,
        populate_by_name=True,
        extra="ignore",
        frozen=True,
    )

    id: str = Field(strict=True)
    """The dispatch job id; the same on every retry (the idempotency key)."""
    type: str = Field(strict=True)
    """The event type code."""
    attempt_number: int = Field(strict=True, ge=1)
    """1 on the first delivery, then 2, 3, ... on retries."""
    time: datetime | None = None
    """When the job was created (UTC)."""
    data_content_type: str | None = Field(default=None, strict=True)
    source: str | None = Field(default=None, strict=True)
    subject: str | None = Field(default=None, strict=True)
    correlation_id: str | None = Field(default=None, strict=True)
    message_group: str | None = Field(default=None, strict=True)
    client_id: str | None = Field(default=None, strict=True)
    client_code: str | None = Field(default=None, strict=True)
    """Appears only together with ``client_id``."""
    context_data: tuple[ContextEntry, ...] = ()
    """The event's context data, in the order sent (a key may repeat); for a dispatch job created
    directly, the job's metadata. Empty when the envelope has none. See :meth:`context_value`."""
    data: T | None = None
    """The payload; ``None`` when the job has no payload."""

    def context_value(self, key: str) -> str | None:
        """The value of the first context data entry named ``key``, or ``None``."""
        for entry in self.context_data:
            if entry.key == key:
                return entry.value
        return None

    @field_validator("context_data", mode="before")
    @classmethod
    def _null_context_is_empty(cls, value: object) -> object:
        return () if value is None else value

    @model_serializer(mode="wrap")
    def _omit_empty_context(self, handler: SerializerFunctionWrapHandler) -> Any:
        # As on the wire: no contextData member when there is none.
        out: object = handler(self)
        if self.context_data or not isinstance(out, dict):
            return out
        fields = cast("dict[str, Any]", out)
        fields.pop("contextData", None)
        fields.pop("context_data", None)
        return fields

    @field_validator("time", mode="before")
    @classmethod
    def _time_is_text(cls, value: object) -> object:
        # Pydantic would read a number as a Unix timestamp; the platform only sends RFC 3339 text.
        if value is not None and not isinstance(value, str):
            raise ValueError("time must be an RFC 3339 string")
        return value


def _reject_constant(name: str) -> Any:
    raise ValueError(f"{name} is not valid JSON")


def _load(raw_body: bytes | str) -> object:
    try:
        return json.loads(raw_body, parse_constant=_reject_constant)
    except (
        ValueError,
        RecursionError,
    ) as exc:  # JSONDecodeError and UnicodeDecodeError are ValueErrors
        raise DeliveryParseError(f"delivery body is not valid JSON: {exc}") from exc


def _describe(exc: ValidationError) -> str:
    parts: list[str] = []
    for err in exc.errors(include_url=False, include_input=False):
        where = ".".join(str(p) for p in err["loc"]) or "(body)"
        parts.append(f"{where}: {err['msg']}")
    return "; ".join(parts)


@overload
def parse_delivery(raw_body: bytes | str) -> Delivery[Any]: ...
@overload
def parse_delivery(raw_body: bytes | str, data_type: type[T]) -> Delivery[T]: ...
def parse_delivery(raw_body: bytes | str, data_type: type[T] | None = None) -> Delivery[Any]:
    """Parse a delivery envelope.

    Args:
        raw_body: The request body (verify its signature first).
        data_type: What ``data`` should be validated into: a pydantic model, a dataclass,
            ``list[...]``, ``dict[...]``, a scalar type, anything pydantic's ``TypeAdapter``
            accepts. Validation is pydantic's default (lax) mode. ``None`` leaves ``data`` as the
            plain JSON value.

    Raises:
        DeliveryParseError: the body is not JSON, not an object, ``id``/``type`` are missing or
            not strings, ``attemptNumber`` is not an integer of at least 1, ``contextData`` is not
            a list of objects with a string ``key`` and ``value``, or ``data`` does not match
            ``data_type``.
    """
    obj = _load(raw_body)
    if not isinstance(obj, dict):
        raise DeliveryParseError("delivery body is not a JSON object")
    body = cast("dict[str, Any]", obj)
    try:
        envelope = Delivery[Any].model_validate(body)
    except ValidationError as exc:
        raise DeliveryParseError(f"invalid delivery envelope: {_describe(exc)}") from exc
    if data_type is None or envelope.data is None:
        return envelope
    try:
        data = TypeAdapter(data_type).validate_python(envelope.data)
    except ValidationError as exc:
        raise DeliveryParseError(
            f"delivery data does not match {data_type!r}: {_describe(exc)}"
        ) from exc
    return cast("Delivery[T]", envelope.model_copy(update={"data": data}))
