"""Outbox row types and the driver contracts."""

from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime
from typing import Final, Literal, Protocol, runtime_checkable

__all__ = [
    "AsyncOutboxDriver",
    "MessageType",
    "OutboxDriver",
    "OutboxMessage",
    "OutboxStatus",
]

MessageType = Literal["EVENT", "DISPATCH_JOB", "AUDIT_LOG"]


class OutboxStatus:
    """Status codes of the outbox poller (SMALLINT, not strings).

    Only ``PENDING`` is written by the SDK; every other value is set by the poller.
    """

    PENDING: Final = 0
    SUCCESS: Final = 1
    BAD_REQUEST: Final = 2
    INTERNAL_ERROR: Final = 3
    UNAUTHORIZED: Final = 4
    FORBIDDEN: Final = 5
    GATEWAY_ERROR: Final = 6
    IN_PROGRESS: Final = 9


@dataclass(frozen=True, slots=True)
class OutboxMessage:
    """One ``outbox_messages`` row to be written (``retry_count`` and ``error_message`` default)."""

    id: str
    type: MessageType
    message_group: str | None
    payload: str
    status: int
    created_at: datetime
    """UTC, timezone-aware."""
    updated_at: datetime
    client_id: str
    payload_size: int
    """Byte length of ``payload`` as UTF-8."""
    headers: dict[str, str] | None


@runtime_checkable
class OutboxDriver(Protocol):
    """Writes outbox rows on the caller's transaction. Never commits."""

    def insert(self, message: OutboxMessage) -> None: ...

    def insert_batch(self, messages: list[OutboxMessage]) -> None: ...


@runtime_checkable
class AsyncOutboxDriver(Protocol):
    """Async :class:`OutboxDriver`."""

    async def insert(self, message: OutboxMessage) -> None: ...

    async def insert_batch(self, messages: list[OutboxMessage]) -> None: ...
