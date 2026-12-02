"""Immutable DTOs for the three outbox row types, with ``with_*`` builders.

Every ``with_*`` returns a new instance. The payload each DTO produces is one item of the
platform's batch endpoints (``/api/events/batch``, ``/api/dispatch-jobs/batch``,
``/api/audit-logs/batch``): camelCase members, ``None`` members left out.
"""

from __future__ import annotations

import json
from collections.abc import Iterable, Mapping
from dataclasses import dataclass, field, replace
from datetime import UTC, datetime
from types import MappingProxyType
from typing import Any, Literal, cast

from flowcatalyst.outbox.qualified_code import assert_qualified_code

__all__ = [
    "CreateAuditLogDto",
    "CreateDispatchJobDto",
    "CreateEventDto",
    "DispatchMode",
    "encode_json",
    "format_instant",
]

DispatchMode = Literal["IMMEDIATE", "NEXT_ON_ERROR", "BLOCK_ON_ERROR"]


def encode_json(value: Any) -> str:
    """Compact JSON text, UTF-8 safe, no NaN/Infinity.

    Raises:
        ValueError: ``value`` is not JSON-encodable (an unsupported type, NaN or Infinity, a
            circular structure, or text that is not valid Unicode).
    """
    try:
        text = json.dumps(value, ensure_ascii=False, separators=(",", ":"), allow_nan=False)
        text.encode("utf-8")  # a lone surrogate would only fail later, at the driver
    except (TypeError, ValueError, RecursionError) as exc:
        raise ValueError(f"value is not JSON-encodable: {exc}") from exc
    return text


def format_instant(value: datetime) -> str:
    """UTC ISO 8601 with milliseconds and a ``Z`` (``2026-10-08T10:15:30.123Z``), as TS does.

    Raises:
        ValueError: ``value`` has no time zone.
    """
    if value.tzinfo is None:
        raise ValueError("datetime must be timezone-aware")
    utc = value.astimezone(UTC)
    return utc.strftime("%Y-%m-%dT%H:%M:%S.") + f"{utc.microsecond // 1000:03d}Z"


def _wire_data(value: Any, encoded: str) -> Any:
    """Objects and arrays travel as a string holding their JSON; scalars as the JSON value itself.

    The platform unwraps only an encoded object or array at ingest (the SDK writers' historical
    form). An encoded scalar would arrive double-quoted (``"data":"\\"hello\\""`` -> ``'"hello"'``),
    so scalars are written as the value. The known cost: a ``str`` whose text is itself a JSON
    object or array arrives as that object.
    """
    if isinstance(value, dict | list | tuple):
        return encoded
    return value


def _pairs(entries: Mapping[str, str] | Iterable[tuple[str, str]]) -> tuple[tuple[str, str], ...]:
    if isinstance(entries, Mapping):
        mapping = cast("Mapping[str, str]", entries)
        return tuple((str(k), str(v)) for k, v in mapping.items())
    return tuple((str(k), str(v)) for k, v in entries)


def _drop_none(obj: dict[str, Any]) -> dict[str, Any]:
    return {k: v for k, v in obj.items() if v is not None}


@dataclass(frozen=True)
class CreateEventDto:
    """An event for ``/api/events/batch``.

    ``type`` must be a fully qualified ``application:subdomain:aggregate:action`` code.

    ``data`` may be any JSON value (dict, list, str, int, float, bool, None). A dict or list is
    written to the outbox as a JSON string holding the encoded value (``"data":"{\\"a\\":1}"``);
    a scalar is written as the JSON value itself (``"data":"hello"``, ``"data":42``,
    ``"data":null``). The platform unwraps only an encoded object or array, so an encoded scalar
    would arrive double-quoted. Known cost: a ``str`` whose text is a JSON object or array
    arrives as that object; wrap it in a dict to send it as text. A dict, list or tuple is copied
    when the DTO is created, so changing it afterwards does not change the event.

    >>> event = (
    ...     CreateEventDto.create("shop:sales:order:placed", {"orderId": "123"})
    ...     .with_source("shop:sales")
    ...     .with_correlation_id("corr-456")
    ... )
    """

    type: str
    data: Any
    source: str | None = None
    subject: str | None = None
    correlation_id: str | None = None
    causation_id: str | None = None
    deduplication_id: str | None = None
    message_group: str | None = None
    client_code: str | None = None
    """FlowCatalyst client (by code) this event belongs to; resolved to a client at ingest."""
    context_data: tuple[tuple[str, str], ...] = ()
    headers: Mapping[str, str] = field(default_factory=lambda: MappingProxyType({}))
    _data_json: str = field(init=False, repr=False, compare=False, default="")

    def __post_init__(self) -> None:
        assert_qualified_code(self.type, "Event type")
        encoded = encode_json(self.data)
        object.__setattr__(self, "_data_json", encoded)
        if isinstance(self.data, dict | list | tuple):
            # A snapshot: changing the caller's dict later must not change this event.
            object.__setattr__(self, "data", json.loads(encoded))
        object.__setattr__(self, "headers", MappingProxyType(dict(self.headers)))

    @classmethod
    def create(cls, type: str, data: Any) -> CreateEventDto:
        """Raises ``ValueError`` for an unqualified ``type`` or data JSON cannot encode."""
        return cls(type=type, data=data)

    def with_source(self, source: str) -> CreateEventDto:
        return replace(self, source=source)

    def with_subject(self, subject: str) -> CreateEventDto:
        return replace(self, subject=subject)

    def with_correlation_id(self, correlation_id: str) -> CreateEventDto:
        return replace(self, correlation_id=correlation_id)

    def with_causation_id(self, causation_id: str) -> CreateEventDto:
        return replace(self, causation_id=causation_id)

    def with_deduplication_id(self, deduplication_id: str) -> CreateEventDto:
        return replace(self, deduplication_id=deduplication_id)

    def with_message_group(self, message_group: str) -> CreateEventDto:
        return replace(self, message_group=message_group)

    def with_client_code(self, client_code: str) -> CreateEventDto:
        return replace(self, client_code=client_code)

    def with_headers(self, headers: Mapping[str, str]) -> CreateEventDto:
        """Outbox row headers (the ``headers`` column); merged over any set before."""
        return replace(self, headers={**self.headers, **headers})

    def with_context_data(
        self, context_data: Mapping[str, str] | Iterable[tuple[str, str]]
    ) -> CreateEventDto:
        """Append ``contextData`` ``{key, value}`` pairs (kept in order)."""
        return replace(self, context_data=(*self.context_data, *_pairs(context_data)))

    def to_payload(self, row_id: str | None = None) -> dict[str, Any]:
        """The batch item. ``None`` members are left out, except an explicit ``data=None``.

        Without an explicit (non-blank) ``deduplication_id``, ``row_id`` (the outbox row's id)
        is used, so a batch the outbox processor sends again after a lost response does not
        create a second event.
        """
        dedup = (
            row_id
            if self.deduplication_id is None or not self.deduplication_id.strip()
            else self.deduplication_id
        )
        payload = _drop_none(
            {
                "specVersion": "1.0",
                "type": self.type,
                "source": self.source,
                "subject": self.subject,
            }
        )
        payload["data"] = _wire_data(self.data, self._data_json)
        payload.update(
            _drop_none(
                {
                    "correlationId": self.correlation_id,
                    "causationId": self.causation_id,
                    "deduplicationId": dedup,
                    "messageGroup": self.message_group,
                    "clientCode": self.client_code,
                    "contextData": [{"key": k, "value": v} for k, v in self.context_data] or None,
                }
            )
        )
        return payload


@dataclass(frozen=True)
class CreateAuditLogDto:
    """An audit entry for ``/api/audit-logs/batch``.

    The platform refuses an audit row without ``principal_id``, and requires ``application_code``
    of an application-scoped credential.

    >>> audit = (
    ...     CreateAuditLogDto.create("Order", "ord_1", "place-order")
    ...     .with_operation_data({"customer": "Acme"})
    ...     .with_principal_id("prn_1")
    ... )
    """

    entity_type: str
    entity_id: str
    operation: str
    operation_data: Mapping[str, Any] | None = None
    principal_id: str | None = None
    performed_at: datetime | None = None
    """Timezone-aware; defaults to the time the payload is built."""
    source: str | None = None
    correlation_id: str | None = None
    application_code: str | None = None
    client_code: str | None = None
    metadata: Mapping[str, str] = field(default_factory=lambda: MappingProxyType({}))
    headers: Mapping[str, str] = field(default_factory=lambda: MappingProxyType({}))
    _operation_data_json: str | None = field(init=False, repr=False, compare=False, default=None)

    def __post_init__(self) -> None:
        if self.operation_data is not None:
            object.__setattr__(self, "_operation_data_json", encode_json(dict(self.operation_data)))
        if self.performed_at is not None:
            format_instant(self.performed_at)  # rejects a naive datetime now, not at write time
        object.__setattr__(self, "metadata", MappingProxyType(dict(self.metadata)))
        object.__setattr__(self, "headers", MappingProxyType(dict(self.headers)))

    @classmethod
    def create(cls, entity_type: str, entity_id: str, operation: str) -> CreateAuditLogDto:
        return cls(entity_type=entity_type, entity_id=entity_id, operation=operation)

    def with_operation_data(self, operation_data: Mapping[str, Any]) -> CreateAuditLogDto:
        return replace(self, operation_data=operation_data)

    def with_principal_id(self, principal_id: str) -> CreateAuditLogDto:
        return replace(self, principal_id=principal_id)

    def with_performed_at(self, performed_at: datetime) -> CreateAuditLogDto:
        return replace(self, performed_at=performed_at)

    def with_source(self, source: str) -> CreateAuditLogDto:
        return replace(self, source=source)

    def with_correlation_id(self, correlation_id: str) -> CreateAuditLogDto:
        return replace(self, correlation_id=correlation_id)

    def with_application_code(self, application_code: str) -> CreateAuditLogDto:
        return replace(self, application_code=application_code)

    def with_client_code(self, client_code: str) -> CreateAuditLogDto:
        return replace(self, client_code=client_code)

    def with_metadata(self, metadata: Mapping[str, str]) -> CreateAuditLogDto:
        return replace(self, metadata={**self.metadata, **metadata})

    def with_headers(self, headers: Mapping[str, str]) -> CreateAuditLogDto:
        return replace(self, headers={**self.headers, **headers})

    def to_payload(self) -> dict[str, Any]:
        """The batch item; ``operationData`` is a string holding the encoded object."""
        return _drop_none(
            {
                "entityType": self.entity_type,
                "entityId": self.entity_id,
                "operation": self.operation,
                "operationData": self._operation_data_json,
                "principalId": self.principal_id,
                "performedAt": format_instant(self.performed_at or datetime.now(UTC)),
                "source": self.source,
                "correlationId": self.correlation_id,
                "applicationCode": self.application_code,
                "clientCode": self.client_code,
                "metadata": dict(self.metadata) or None,
            }
        )


@dataclass(frozen=True)
class CreateDispatchJobDto:
    """A dispatch job for ``/api/dispatch-jobs/batch``.

    ``code`` must be a fully qualified ``application:subdomain:aggregate:action`` code: the
    platform facets on its segments and resolves delivery signing credentials from the
    application segment.

    ``payload`` is the body delivered to ``target_url``: a ``str`` is sent as is, a dict or list
    is JSON-encoded first.

    >>> job = CreateDispatchJobDto.create(
    ...     "order-service",
    ...     "shop:orders:order:process",
    ...     "https://api.example.com/webhook",
    ...     {"orderId": "123"},
    ...     "pool-1",
    ... ).with_timeout_seconds(60)
    """

    source: str
    code: str
    target_url: str
    payload: str
    dispatch_pool_id: str
    subject: str | None = None
    correlation_id: str | None = None
    event_id: str | None = None
    metadata_pairs: tuple[tuple[str, str], ...] = ()
    """Metadata pairs in the order they were added; sent in this order."""
    payload_content_type: str = "application/json"
    data_only: bool = True
    message_group: str | None = None
    mode: DispatchMode | None = None
    sequence: int | None = None
    timeout_seconds: int = 30
    max_retries: int = 5
    idempotency_key: str | None = None
    external_id: str | None = None
    connection_id: str | None = None
    queue: str | None = None

    def __post_init__(self) -> None:
        assert_qualified_code(self.code, "Dispatch job code")

    @classmethod
    def create(
        cls,
        source: str,
        code: str,
        target_url: str,
        payload: str | Mapping[str, Any] | list[Any],
        dispatch_pool_id: str,
    ) -> CreateDispatchJobDto:
        text = payload if isinstance(payload, str) else encode_json(payload)
        return cls(
            source=source,
            code=code,
            target_url=target_url,
            payload=text,
            dispatch_pool_id=dispatch_pool_id,
        )

    @property
    def metadata(self) -> dict[str, str]:
        """The metadata as a dict (a view of :attr:`metadata_pairs`)."""
        return dict(self.metadata_pairs)

    def with_subject(self, subject: str) -> CreateDispatchJobDto:
        return replace(self, subject=subject)

    def with_correlation_id(self, correlation_id: str) -> CreateDispatchJobDto:
        return replace(self, correlation_id=correlation_id)

    def with_event_id(self, event_id: str) -> CreateDispatchJobDto:
        return replace(self, event_id=event_id)

    def with_metadata(
        self, key_or_metadata: str | Mapping[str, str], value: str | None = None
    ) -> CreateDispatchJobDto:
        """Add metadata, ``(key, value)`` or a mapping. An existing key keeps its place and takes
        the new value; a new key goes last. Pairs are sent in this order."""
        if isinstance(key_or_metadata, str):
            added = [(key_or_metadata, "" if value is None else value)]
        else:
            added = [(str(k), str(v)) for k, v in key_or_metadata.items()]
        pairs = list(self.metadata_pairs)
        for k, v in added:
            at = next((i for i, (existing, _) in enumerate(pairs) if existing == k), None)
            if at is None:
                pairs.append((k, v))
            else:
                pairs[at] = (k, v)
        return replace(self, metadata_pairs=tuple(pairs))

    def with_payload_content_type(self, payload_content_type: str) -> CreateDispatchJobDto:
        return replace(self, payload_content_type=payload_content_type)

    def with_data_only(self, data_only: bool) -> CreateDispatchJobDto:
        return replace(self, data_only=data_only)

    def with_message_group(self, message_group: str) -> CreateDispatchJobDto:
        return replace(self, message_group=message_group)

    def with_mode(self, mode: DispatchMode) -> CreateDispatchJobDto:
        """Ordering within the message group; unset defaults to NEXT_ON_ERROR on the platform."""
        return replace(self, mode=mode)

    def with_sequence(self, sequence: int) -> CreateDispatchJobDto:
        return replace(self, sequence=sequence)

    def with_timeout_seconds(self, timeout_seconds: int) -> CreateDispatchJobDto:
        return replace(self, timeout_seconds=timeout_seconds)

    def with_max_retries(self, max_retries: int) -> CreateDispatchJobDto:
        return replace(self, max_retries=max_retries)

    def with_idempotency_key(self, idempotency_key: str) -> CreateDispatchJobDto:
        """Makes the create idempotent: the first job with a key, within its application (the
        code's first segment) and client, wins it; a repeat answers that job's id and creates
        nothing. At most 100 characters."""
        return replace(self, idempotency_key=idempotency_key)

    def with_external_id(self, external_id: str) -> CreateDispatchJobDto:
        return replace(self, external_id=external_id)

    def with_connection_id(self, connection_id: str) -> CreateDispatchJobDto:
        """The connection the job is delivered through (pausing it holds the job; with no
        subscription its service account signs the delivery)."""
        return replace(self, connection_id=connection_id)

    def with_queue(self, queue: str) -> CreateDispatchJobDto:
        """``DEFAULT`` or ``HIGH_PRIORITY``. Not validated here: the platform rejects an invalid
        value."""
        return replace(self, queue=queue)

    def to_payload(self) -> dict[str, Any]:
        """The batch item; ``None`` members are left out."""
        return _drop_none(
            {
                "source": self.source,
                "code": self.code,
                "targetUrl": self.target_url,
                "payload": self.payload,
                "payloadContentType": self.payload_content_type,
                "dispatchPoolId": self.dispatch_pool_id,
                "subject": self.subject,
                "correlationId": self.correlation_id,
                "eventId": self.event_id,
                # The platform takes a list of {key, value}; an object fails the whole batch.
                "metadata": [{"key": k, "value": v} for k, v in self.metadata_pairs] or None,
                "dataOnly": self.data_only,
                "messageGroup": self.message_group,
                "mode": self.mode,
                "sequence": self.sequence,
                "timeoutSeconds": self.timeout_seconds,
                "maxRetries": self.max_retries,
                "idempotencyKey": self.idempotency_key,
                "externalId": self.external_id,
                "connectionId": self.connection_id,
                "queue": self.queue,
            }
        )
