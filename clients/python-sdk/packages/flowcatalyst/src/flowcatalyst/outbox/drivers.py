"""Bundled outbox drivers for PEP 249 connections.

The driver writes on the connection (or cursor) *you* pass, so the outbox row is part of your own
database transaction: it exists only if your business writes commit. The driver **never commits,
rolls back or opens a transaction**; that is the caller's.

* :class:`DbApiOutboxDriver`: any synchronous PEP 249 connection or cursor (psycopg 3, PyMySQL,
  mysqlclient; all use ``%s`` placeholders).
* :class:`AsyncDbApiOutboxDriver`: psycopg 3 ``AsyncConnection`` / ``AsyncCursor`` and
  aiomysql-style connections (``async with conn.cursor() as cur``).

Neither imports a database driver; install the one you use.

The table is the one the platform's outbox poller reads (``outbox_messages``); the DDL is in
:data:`CREATE_TABLE_POSTGRES` and :data:`CREATE_TABLE_MYSQL` (in production, use your migration
tool). Timestamps are sent as UTC text (``2026-12-01 10:15:02.481``, plus ``+00:00`` on Postgres so
a ``timestamptz`` column stores the right instant whatever the session's time zone).
"""

from __future__ import annotations

import json
import re
from collections.abc import Callable
from contextlib import AbstractAsyncContextManager
from datetime import UTC, datetime
from typing import Any, Final, Literal, Protocol, runtime_checkable

from flowcatalyst.outbox.types import OutboxMessage

__all__ = [
    "CREATE_TABLE_MYSQL",
    "CREATE_TABLE_POSTGRES",
    "DEFAULT_TABLE",
    "AsyncDbApiOutboxDriver",
    "DbApiOutboxDriver",
    "Dialect",
    "insert_statement",
    "message_params",
]

Dialect = Literal["postgres", "mysql"]

DEFAULT_TABLE: Final = "outbox_messages"

_TABLE_NAME = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$")

_INSERT = (
    "INSERT INTO {table} (\n"
    "  id, type, message_group, payload, status, created_at, updated_at,\n"
    "  client_id, payload_size, headers\n"
    ")\n"
    "VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s)"
)

CREATE_TABLE_POSTGRES: Final = """\
CREATE TABLE IF NOT EXISTS outbox_messages (
    id VARCHAR(26) PRIMARY KEY,
    type VARCHAR(20) NOT NULL,
    message_group VARCHAR(255),
    payload TEXT NOT NULL,
    status SMALLINT NOT NULL DEFAULT 0,
    retry_count SMALLINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    error_message TEXT,
    client_id VARCHAR(26),
    payload_size INTEGER,
    headers JSONB
);
CREATE INDEX IF NOT EXISTS idx_outbox_messages_pending
    ON outbox_messages(status, message_group, created_at)
    WHERE status = 0;
CREATE INDEX IF NOT EXISTS idx_outbox_messages_stuck
    ON outbox_messages(status, created_at)
    WHERE status = 9;
CREATE INDEX IF NOT EXISTS idx_outbox_client_pending
    ON outbox_messages(client_id, status, created_at);
"""
"""The Postgres table and indexes (the same DDL the Go and TypeScript SDKs document)."""

CREATE_TABLE_MYSQL: Final = """\
CREATE TABLE IF NOT EXISTS outbox_messages (
    id VARCHAR(26) PRIMARY KEY,
    type VARCHAR(20) NOT NULL,
    message_group VARCHAR(255),
    payload LONGTEXT NOT NULL,
    status SMALLINT NOT NULL DEFAULT 0,
    retry_count SMALLINT NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    error_message TEXT,
    client_id VARCHAR(26),
    payload_size BIGINT,
    headers JSON,
    INDEX idx_outbox_messages_pending (status, message_group, created_at),
    INDEX idx_outbox_messages_stuck (status, created_at),
    INDEX idx_outbox_client_pending (client_id, status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
"""
"""The MySQL 8 / MariaDB table (one statement; the indexes are inline)."""


def insert_statement(table: str = DEFAULT_TABLE) -> str:
    """The outbox INSERT with ``%s`` placeholders (the framework's statement, byte for byte).

    ``retry_count`` and ``error_message`` are left to their column defaults.

    Raises:
        ValueError: ``table`` is not a plain or schema-qualified identifier.
    """
    if not _TABLE_NAME.match(table):
        raise ValueError(f"outbox: invalid table name {table!r}")
    return _INSERT.format(table=table)


def _timestamp(value: datetime, dialect: Dialect) -> str:
    utc = value.astimezone(UTC)
    text = utc.strftime("%Y-%m-%d %H:%M:%S.") + f"{utc.microsecond // 1000:03d}"
    return text + "+00:00" if dialect == "postgres" else text


def message_params(message: OutboxMessage, dialect: Dialect) -> tuple[Any, ...]:
    """The INSERT arguments for ``message`` in column order."""
    return (
        message.id,
        message.type,
        message.message_group,
        message.payload,
        message.status,
        _timestamp(message.created_at, dialect),
        _timestamp(message.updated_at, dialect),
        message.client_id,
        message.payload_size,
        json.dumps(message.headers, ensure_ascii=False) if message.headers else None,
    )


def _check_dialect(dialect: str) -> None:
    if dialect not in ("postgres", "mysql"):
        raise ValueError(f"outbox: dialect must be 'postgres' or 'mysql', not {dialect!r}")


class DbApiCursor(Protocol):
    """The slice of a PEP 249 cursor the driver uses."""

    def execute(self, operation: Any, parameters: Any = ..., /) -> object: ...

    def executemany(self, operation: Any, seq_of_parameters: Any, /) -> object: ...

    def close(self) -> object: ...


@runtime_checkable
class DbApiConnection(Protocol):
    """The slice of a PEP 249 connection the driver uses."""

    def cursor(self) -> DbApiCursor: ...


class AsyncDbApiCursor(Protocol):
    """The slice of an async cursor (psycopg ``AsyncCursor``, aiomysql ``Cursor``) used."""

    async def execute(self, operation: Any, parameters: Any = ..., /) -> object: ...

    async def executemany(self, operation: Any, seq_of_parameters: Any, /) -> object: ...


@runtime_checkable
class AsyncDbApiConnection(Protocol):
    """An async connection whose ``cursor()`` is an async context manager."""

    def cursor(self) -> AbstractAsyncContextManager[AsyncDbApiCursor]: ...


class DbApiOutboxDriver:
    """Writes outbox rows on your synchronous PEP 249 connection or cursor; never commits.

    Args:
        connection: The connection (or a cursor) that holds your transaction. Given a
            connection, the driver opens a short-lived cursor per write; given a cursor, it
            uses it as is. Either way the rows join your transaction.
        dialect: ``"postgres"`` or ``"mysql"`` (MariaDB too).
        table: The outbox table; a plain or schema-qualified identifier.

    >>> with psycopg.connect(dsn) as conn:                    # doctest: +SKIP
    ...     driver = DbApiOutboxDriver(conn, "postgres")
    ...     outbox = OutboxManager(driver, client_id)
    ...     conn.execute("UPDATE orders SET status = 'shipped' WHERE id = %s", (order_id,))
    ...     outbox.create_event(event)
    ...     # leaving the block commits both, or rolls both back
    """

    def __init__(
        self,
        connection: DbApiConnection | DbApiCursor,
        dialect: Dialect,
        *,
        table: str = DEFAULT_TABLE,
    ) -> None:
        _check_dialect(dialect)
        self._target = connection
        self._dialect: Dialect = dialect
        self._sql = insert_statement(table)

    def insert(self, message: OutboxMessage) -> None:
        self._run(lambda cur: cur.execute(self._sql, message_params(message, self._dialect)))

    def insert_batch(self, messages: list[OutboxMessage]) -> None:
        if not messages:
            return
        rows = [message_params(m, self._dialect) for m in messages]
        self._run(lambda cur: cur.executemany(self._sql, rows))

    def _run(self, work: Callable[[DbApiCursor], object]) -> None:
        target = self._target
        if isinstance(target, DbApiConnection):
            cur = target.cursor()
            try:
                work(cur)
            finally:
                cur.close()
        else:
            work(target)


class AsyncDbApiOutboxDriver:
    """:class:`DbApiOutboxDriver` for async connections; never commits.

    Takes a psycopg 3 ``AsyncConnection`` / ``AsyncCursor`` or an aiomysql-style connection
    (``async with conn.cursor() as cur``) or cursor.
    """

    def __init__(
        self,
        connection: AsyncDbApiConnection | AsyncDbApiCursor,
        dialect: Dialect,
        *,
        table: str = DEFAULT_TABLE,
    ) -> None:
        _check_dialect(dialect)
        self._target = connection
        self._dialect: Dialect = dialect
        self._sql = insert_statement(table)

    async def insert(self, message: OutboxMessage) -> None:
        params = message_params(message, self._dialect)
        target = self._target
        if isinstance(target, AsyncDbApiConnection):
            async with target.cursor() as cur:
                await cur.execute(self._sql, params)
        else:
            await target.execute(self._sql, params)

    async def insert_batch(self, messages: list[OutboxMessage]) -> None:
        if not messages:
            return
        rows = [message_params(m, self._dialect) for m in messages]
        target = self._target
        if isinstance(target, AsyncDbApiConnection):
            async with target.cursor() as cur:
                await cur.executemany(self._sql, rows)
        else:
            await target.executemany(self._sql, rows)
