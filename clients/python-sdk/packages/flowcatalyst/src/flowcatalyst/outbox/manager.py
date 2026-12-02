"""``OutboxManager`` and ``AsyncOutboxManager``: build outbox rows and hand them to a driver."""

from __future__ import annotations

from collections.abc import Callable
from datetime import UTC, datetime
from typing import Any

from flowcatalyst.outbox import tsid
from flowcatalyst.outbox.dto import (
    CreateAuditLogDto,
    CreateDispatchJobDto,
    CreateEventDto,
    encode_json,
)
from flowcatalyst.outbox.types import (
    AsyncOutboxDriver,
    MessageType,
    OutboxDriver,
    OutboxMessage,
    OutboxStatus,
)

__all__ = ["AsyncOutboxManager", "OutboxManager"]


def _utcnow() -> datetime:
    now = datetime.now(UTC)
    return now.replace(microsecond=now.microsecond // 1000 * 1000)  # millisecond precision


class _RowBuilder:
    """What the sync and async managers share: ids, payload text and the row."""

    def __init__(self, client_id: str, clock: Callable[[], datetime] | None) -> None:
        if not client_id or not client_id.strip():
            raise ValueError(
                "OutboxManager: client_id is required. Provide a valid client ID when "
                "constructing the OutboxManager."
            )
        self._client_id = client_id
        self._clock = clock or _utcnow

    def _message(
        self,
        id_: str,
        type_: MessageType,
        payload: dict[str, Any],
        message_group: str | None,
        headers: dict[str, str] | None,
    ) -> OutboxMessage:
        text = encode_json(payload)
        now = self._clock()
        return OutboxMessage(
            id=id_,
            type=type_,
            message_group=message_group,
            payload=text,
            status=OutboxStatus.PENDING,
            created_at=now,
            updated_at=now,
            client_id=self._client_id,
            payload_size=len(text.encode("utf-8")),
            headers=headers or None,
        )

    def _event(self, event: CreateEventDto) -> OutboxMessage:
        id_ = tsid.generate()
        return self._message(
            id_, "EVENT", event.to_payload(id_), event.message_group, dict(event.headers) or None
        )

    def _dispatch_job(self, job: CreateDispatchJobDto) -> OutboxMessage:
        job.validate()
        id_ = job.id if job.id is not None else tsid.generate()
        return self._message(id_, "DISPATCH_JOB", job.to_payload(id_), job.message_group, None)

    def _audit_log(self, audit_log: CreateAuditLogDto) -> OutboxMessage:
        return self._message(
            tsid.generate(),
            "AUDIT_LOG",
            audit_log.to_payload(),
            None,
            dict(audit_log.headers) or None,
        )


class OutboxManager(_RowBuilder):
    """Writes events, dispatch jobs and audit entries to the outbox through a driver.

    The row joins whatever transaction the driver's connection holds, so the outbox write is
    atomic with your business writes. Each ``create_*`` returns the row id(s), generated TSIDs.

    Args:
        driver: e.g. ``DbApiOutboxDriver(conn, "postgres")``.
        client_id: The outbox row's ``client_id`` column (the platform client id); required.
        clock: The time source for ``created_at`` / ``updated_at`` (UTC, aware); for tests.
    """

    def __init__(
        self,
        driver: OutboxDriver,
        client_id: str,
        *,
        clock: Callable[[], datetime] | None = None,
    ) -> None:
        super().__init__(client_id, clock)
        self._driver = driver

    @property
    def driver(self) -> OutboxDriver:
        return self._driver

    def create_event(self, event: CreateEventDto) -> str:
        message = self._event(event)
        self._driver.insert(message)
        return message.id

    def create_events(self, events: list[CreateEventDto]) -> list[str]:
        messages = [self._event(e) for e in events]
        if messages:
            self._driver.insert_batch(messages)
        return [m.id for m in messages]

    def create_dispatch_job(self, job: CreateDispatchJobDto) -> str:
        message = self._dispatch_job(job)
        self._driver.insert(message)
        return message.id

    def create_dispatch_jobs(self, jobs: list[CreateDispatchJobDto]) -> list[str]:
        messages = [self._dispatch_job(j) for j in jobs]
        if messages:
            self._driver.insert_batch(messages)
        return [m.id for m in messages]

    def create_audit_log(self, audit_log: CreateAuditLogDto) -> str:
        message = self._audit_log(audit_log)
        self._driver.insert(message)
        return message.id

    def create_audit_logs(self, audit_logs: list[CreateAuditLogDto]) -> list[str]:
        messages = [self._audit_log(a) for a in audit_logs]
        if messages:
            self._driver.insert_batch(messages)
        return [m.id for m in messages]


class AsyncOutboxManager(_RowBuilder):
    """:class:`OutboxManager` for an :class:`AsyncOutboxDriver`; every ``create_*`` is awaited."""

    def __init__(
        self,
        driver: AsyncOutboxDriver,
        client_id: str,
        *,
        clock: Callable[[], datetime] | None = None,
    ) -> None:
        super().__init__(client_id, clock)
        self._driver = driver

    @property
    def driver(self) -> AsyncOutboxDriver:
        return self._driver

    async def create_event(self, event: CreateEventDto) -> str:
        message = self._event(event)
        await self._driver.insert(message)
        return message.id

    async def create_events(self, events: list[CreateEventDto]) -> list[str]:
        messages = [self._event(e) for e in events]
        if messages:
            await self._driver.insert_batch(messages)
        return [m.id for m in messages]

    async def create_dispatch_job(self, job: CreateDispatchJobDto) -> str:
        message = self._dispatch_job(job)
        await self._driver.insert(message)
        return message.id

    async def create_dispatch_jobs(self, jobs: list[CreateDispatchJobDto]) -> list[str]:
        messages = [self._dispatch_job(j) for j in jobs]
        if messages:
            await self._driver.insert_batch(messages)
        return [m.id for m in messages]

    async def create_audit_log(self, audit_log: CreateAuditLogDto) -> str:
        message = self._audit_log(audit_log)
        await self._driver.insert(message)
        return message.id

    async def create_audit_logs(self, audit_logs: list[CreateAuditLogDto]) -> list[str]:
        messages = [self._audit_log(a) for a in audit_logs]
        if messages:
            await self._driver.insert_batch(messages)
        return [m.id for m in messages]
