"""Immutable DTOs for the three outbox row types, with ``with_*`` builders.

Every ``with_*`` returns a new instance. The payload each DTO produces is one item of the
platform's batch endpoints (``/api/events/batch``, ``/api/dispatch-jobs/batch``,
``/api/audit-logs/batch``): camelCase members, ``None`` members left out.
"""

from __future__ import annotations

import json
import re
from collections.abc import Iterable, Mapping
from dataclasses import dataclass, field, replace
from datetime import UTC, datetime
from types import MappingProxyType
from typing import Any, Literal, cast
from urllib.parse import urlsplit

from flowcatalyst.outbox.qualified_code import assert_qualified_code

__all__ = [
    "CreateAuditLogDto",
    "CreateDispatchJobDto",
    "CreateEventDto",
    "DispatchKind",
    "DispatchMode",
    "encode_json",
    "format_instant",
]

DispatchMode = Literal["IMMEDIATE", "NEXT_ON_ERROR", "BLOCK_ON_ERROR"]
DispatchKind = Literal["EVENT", "TASK"]

_CODE = re.compile(r"[a-z][a-z0-9-]*:.+", re.DOTALL)
_PLATFORM_ID = re.compile(r"[0-9A-Za-z_-]{1,17}")

#: The client code of the platform's own context. It is no client's identifier, so an event or
#: audit payload leaves it out and the credential decides (write-path contract section 7).
_PLATFORM_CLIENT_CODE = "_platform"


def _named_client(client_code: str | None) -> str | None:
    return None if client_code == _PLATFORM_CLIENT_CODE else client_code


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
        """The client (by identifier) this belongs to; ``_platform`` names none and is left out."""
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
                    "clientCode": _named_client(self.client_code),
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
        """The client (by identifier) this belongs to; ``_platform`` names none and is left out."""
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
                "clientCode": _named_client(self.client_code),
                "metadata": dict(self.metadata) or None,
            }
        )


@dataclass(frozen=True)
class CreateDispatchJobDto:
    """A dispatch job for ``/api/dispatch-jobs/batch``.

    Two entry points:

    * :meth:`of` (the Java SDK's ``of``, the shape the shared conformance vector pins): kind
      ``TASK``, ``source`` the code's application segment, payload ``{}`` as
      ``application/json``, ``data_only`` False, and ``timeout_seconds``, ``max_retries``,
      ``sequence``, ``mode`` left to the platform. The code only has to be
      ``{application}:{rest}`` (checked by :meth:`validate`, which the managers call).
    * :meth:`create` (the TypeScript SDK's ``create``): ``data_only`` True, ``timeout_seconds``
      30, ``max_retries`` 5, no kind (the platform's ``EVENT``). ``code`` must be a fully
      qualified ``application:subdomain:aggregate:action`` code: the platform facets on its
      segments and resolves delivery signing credentials from the application segment.

    ``payload`` is the body delivered to ``target_url``: a ``str`` is sent as is, a dict or list
    is JSON-encoded first.

    >>> job = (
    ...     CreateDispatchJobDto.of("ingest:orders:record", "https://api.example.com/records")
    ...     .with_client_code("acme")
    ...     .with_payload("a,b,c", "text/csv")
    ...     .with_message_group("file-123")
    ...     .with_sequence(7)
    ... )
    >>> legacy = CreateDispatchJobDto.create(
    ...     "order-service",
    ...     "shop:orders:order:process",
    ...     "https://api.example.com/webhook",
    ...     {"orderId": "123"},
    ...     "pool-1",
    ... ).with_timeout_seconds(60)
    """

    source: str | None
    code: str
    target_url: str
    payload: str | None
    dispatch_pool_id: str | None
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
    timeout_seconds: int | None = 30
    max_retries: int | None = 5
    idempotency_key: str | None = None
    external_id: str | None = None
    connection_id: str | None = None
    queue: str | None = None
    id: str | None = None
    kind: DispatchKind | None = None
    platform_client_id: str | None = None
    client_code: str | None = None
    subscription_id: str | None = None
    service_account_id: str | None = None
    descriptor: str | None = None
    qualified_code_required: bool = field(default=True, repr=False)

    def __post_init__(self) -> None:
        if self.qualified_code_required:
            assert_qualified_code(self.code, "Dispatch job code")

    @classmethod
    def of(cls, code: str, target_url: str) -> CreateDispatchJobDto:
        """A job for ``code`` delivered to ``target_url``, with the framework's defaults (class
        doc). Nothing is checked until :meth:`validate` (the managers call it).

        ``code`` is ``{application}:{rest}``, the application segment ``[a-z][a-z0-9-]*``, at
        most 255 characters; ``target_url`` an absolute ``http(s)`` URL with a host and no user
        info.
        """
        return cls(
            source=None,
            code=code,
            target_url=target_url,
            payload=None,
            dispatch_pool_id=None,
            kind="TASK",
            data_only=False,
            timeout_seconds=None,
            max_retries=None,
            qualified_code_required=False,
        )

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

    def with_id(self, id: str) -> CreateDispatchJobDto:
        """The job id, ``[0-9A-Za-z_-]{1,17}``. In the outbox the row id is the job id; when
        unset the outbox generates a 13-character TSID for both, so a batch the poller sends
        again creates a job with the same id."""
        return replace(self, id=id)

    def with_kind(self, kind: DispatchKind) -> CreateDispatchJobDto:
        """``TASK`` (a command the application creates for one target) or ``EVENT`` (a job
        fanned out from an event)."""
        return replace(self, kind=kind)

    def with_source(self, source: str) -> CreateDispatchJobDto:
        """1 to 255 characters; when unset, the code's application segment."""
        return replace(self, source=source)

    def with_payload(self, payload: str, content_type: str) -> CreateDispatchJobDto:
        """The delivered body and its content type (1 to 100 characters)."""
        return replace(self, payload=payload, payload_content_type=content_type)

    def with_json_payload(self, value: Any) -> CreateDispatchJobDto:
        """The delivered body: ``value`` as compact JSON, ``application/json``.

        Raises:
            ValueError: ``value`` is not JSON-encodable.
        """
        return self.with_payload(encode_json(value), "application/json")

    def with_subject(self, subject: str) -> CreateDispatchJobDto:
        return replace(self, subject=subject)

    def with_correlation_id(self, correlation_id: str) -> CreateDispatchJobDto:
        return replace(self, correlation_id=correlation_id)

    def with_event_id(self, event_id: str) -> CreateDispatchJobDto:
        """The platform id of the event the job was made for."""
        return replace(self, event_id=event_id)

    def with_platform_client_id(self, platform_client_id: str) -> CreateDispatchJobDto:
        """The client by its platform id (written as ``clientId``, at most 17 characters). Set
        this or :meth:`with_client_code`, not both."""
        return replace(self, platform_client_id=platform_client_id)

    def with_client_code(self, client_code: str) -> CreateDispatchJobDto:
        """The client by its identifier (slug), which the platform resolves at ingest. An unknown
        or unreachable code refuses the whole batch. Stripped when written."""
        return replace(self, client_code=client_code)

    def with_subscription_id(self, subscription_id: str) -> CreateDispatchJobDto:
        return replace(self, subscription_id=subscription_id)

    def with_service_account_id(self, service_account_id: str) -> CreateDispatchJobDto:
        return replace(self, service_account_id=service_account_id)

    def with_dispatch_pool_id(self, dispatch_pool_id: str) -> CreateDispatchJobDto:
        """The platform id of the dispatch pool; unset uses the platform's default pool."""
        return replace(self, dispatch_pool_id=dispatch_pool_id)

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
        """True: the target receives the payload alone; False: the platform's delivery envelope."""
        return replace(self, data_only=data_only)

    def with_message_group(self, message_group: str) -> CreateDispatchJobDto:
        return replace(self, message_group=message_group)

    def with_mode(self, mode: DispatchMode) -> CreateDispatchJobDto:
        """Ordering within the message group; unset defaults to NEXT_ON_ERROR on the platform."""
        return replace(self, mode=mode)

    def with_sequence(self, sequence: int) -> CreateDispatchJobDto:
        """Order within the message group, at least 1 (the platform turns 0 into 99)."""
        return replace(self, sequence=sequence)

    def with_timeout_seconds(self, timeout_seconds: int) -> CreateDispatchJobDto:
        """At least 1 (the platform turns 0 into its default, 30)."""
        return replace(self, timeout_seconds=timeout_seconds)

    def with_max_retries(self, max_retries: int) -> CreateDispatchJobDto:
        """At least 1 (the platform turns 0 into its default, 3)."""
        return replace(self, max_retries=max_retries)

    def with_idempotency_key(self, idempotency_key: str) -> CreateDispatchJobDto:
        """Makes the create idempotent: the first job with a key, within its application (the
        code's first segment) and client, wins it; a repeat answers that job's id and creates
        nothing. Written as given; not blank and at most 100 bytes of UTF-8 (an empty key is
        left out)."""
        return replace(self, idempotency_key=idempotency_key)

    def with_external_id(self, external_id: str) -> CreateDispatchJobDto:
        return replace(self, external_id=external_id)

    def with_connection_id(self, connection_id: str) -> CreateDispatchJobDto:
        """The connection the job is delivered through (pausing it holds the job; with no
        subscription its service account signs the delivery)."""
        return replace(self, connection_id=connection_id)

    def with_queue(self, queue: str) -> CreateDispatchJobDto:
        """``DEFAULT`` or ``HIGH_PRIORITY``, matched ignoring case (written upper-case). Unset
        stays absent."""
        return replace(self, queue=queue)

    def with_descriptor(self, descriptor: str) -> CreateDispatchJobDto:
        """What the job is, in words, for the platform's dispatch-jobs grid (1 to 255
        characters)."""
        return replace(self, descriptor=descriptor)

    def validate(self) -> None:
        """Check the job against the batch endpoint's rules (the framework's write-path
        contract 7a), so a row the platform would refuse terminally is never stored.

        Raises:
            ValueError: naming the first rule broken (messages as the Java and Go SDKs').
        """
        if _CODE.fullmatch(self.code) is None or len(self.code) > 255:
            raise ValueError(
                "dispatch job code must be {application}:{rest} "
                f"(application [a-z][a-z0-9-]*), at most 255 characters: {self.code}"
            )
        if not _valid_target_url(self.target_url):
            raise ValueError(
                "dispatch job targetUrl must be an absolute http(s) URL with a host and no "
                "user info"
            )
        if self.id is not None and _PLATFORM_ID.fullmatch(self.id) is None:
            raise ValueError("id must match [0-9A-Za-z_-]{1,17}")
        for name, value in (
            ("eventId", self.event_id),
            ("platformClientId", self.platform_client_id),
            ("subscriptionId", self.subscription_id),
            ("serviceAccountId", self.service_account_id),
            ("connectionId", self.connection_id),
            ("dispatchPoolId", self.dispatch_pool_id),
        ):
            if value is not None and _PLATFORM_ID.fullmatch(value) is None:
                raise ValueError(f"{name} must match [0-9A-Za-z_-]{{1,17}}")
        if self.platform_client_id is not None and self.client_code is not None:
            raise ValueError(
                "set platformClientId or clientCode, not both "
                "(the platform ignores the code when an id is given)"
            )
        if self.client_code is not None and (
            not self.client_code.strip() or len(self.client_code.strip()) > 100
        ):
            raise ValueError("clientCode must be 1 to 100 characters")
        key = self.idempotency_key
        if key and (not key.strip() or len(key.encode("utf-8")) > 100):
            raise ValueError("idempotencyKey must not be blank and at most 100 bytes (UTF-8)")
        for name, number in (
            ("sequence", self.sequence),
            ("timeoutSeconds", self.timeout_seconds),
            ("maxRetries", self.max_retries),
        ):
            if number is not None and number < 1:
                raise ValueError(
                    f"{name} must be at least 1 (the platform turns 0 into its default)"
                )
        if self.source is not None and (not self.source.strip() or len(self.source) > 255):
            raise ValueError("source must be 1 to 255 characters")
        for name, text in (
            ("messageGroup", self.message_group),
            ("externalId", self.external_id),
            ("subject", self.subject),
            ("descriptor", self.descriptor),
        ):
            if text is not None and (not text.strip() or len(text) > 255):
                raise ValueError(f"{name} must be 1 to 255 characters")
        if self.queue is not None and self.queue.strip().upper() not in (
            "DEFAULT",
            "HIGH_PRIORITY",
        ):
            raise ValueError("queue must be DEFAULT or HIGH_PRIORITY")
        if len(self.metadata_pairs) > 100:
            raise ValueError("metadata must have at most 100 entries")
        if any(not k.strip() for k, _ in self.metadata_pairs):
            raise ValueError("metadata keys must not be blank")
        if not self.payload_content_type or len(self.payload_content_type) > 100:
            raise ValueError("payloadContentType must be 1 to 100 characters")

    def to_payload(self, row_id: str | None = None) -> dict[str, Any]:
        """The batch item, members in the framework's order; ``None`` members are left out.

        ``id`` is the job id given with :meth:`with_id`, else ``row_id`` (the outbox row's id),
        else absent (the platform mints one). A missing ``source`` is the code's application
        segment and a missing payload is ``{}``.
        """
        return _drop_none(
            {
                "id": self.id if self.id is not None else row_id,
                "kind": self.kind,
                "code": self.code,
                "source": self.source if self.source is not None else self.code.split(":")[0],
                "subject": self.subject,
                "targetUrl": self.target_url,
                "payload": self.payload if self.payload is not None else "{}",
                "payloadContentType": self.payload_content_type,
                "dataOnly": self.data_only,
                "externalId": self.external_id,
                "eventId": self.event_id,
                "correlationId": self.correlation_id,
                "clientId": self.platform_client_id,
                "clientCode": None if self.client_code is None else self.client_code.strip(),
                "subscriptionId": self.subscription_id,
                "serviceAccountId": self.service_account_id,
                "dispatchPoolId": self.dispatch_pool_id,
                "messageGroup": self.message_group,
                "mode": self.mode,
                "sequence": self.sequence,
                "timeoutSeconds": self.timeout_seconds,
                "maxRetries": self.max_retries,
                # The platform takes a list of {key, value}; an object fails the whole batch.
                "metadata": [{"key": k, "value": v} for k, v in self.metadata_pairs] or None,
                "queue": None if self.queue is None else self.queue.strip().upper(),
                "descriptor": self.descriptor,
                "connectionId": self.connection_id,
                "idempotencyKey": self.idempotency_key or None,
            }
        )


def _valid_target_url(raw: str | None) -> bool:
    if not isinstance(raw, str):
        return False
    try:
        parts = urlsplit(raw)
        parts.port  # noqa: B018 - raises ValueError for a bad port
    except ValueError:
        return False
    return (
        parts.scheme.lower() in ("http", "https")
        and bool(parts.netloc)
        and "@" not in parts.netloc
        and not parts.netloc.startswith(":")
    )
