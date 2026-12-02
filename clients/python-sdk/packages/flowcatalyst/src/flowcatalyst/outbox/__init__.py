"""Transactional outbox writers.

Write events, dispatch jobs and audit entries to your own ``outbox_messages`` table inside your own
database transaction; the platform's outbox poller (Postgres or MySQL/MariaDB) sends each row's
payload to ``/api/events/batch``, ``/api/dispatch-jobs/batch`` or ``/api/audit-logs/batch``.
"""

from flowcatalyst.outbox.drivers import (
    CREATE_TABLE_MYSQL,
    CREATE_TABLE_POSTGRES,
    DEFAULT_TABLE,
    AsyncDbApiOutboxDriver,
    DbApiOutboxDriver,
    Dialect,
    insert_statement,
)
from flowcatalyst.outbox.dto import (
    CreateAuditLogDto,
    CreateDispatchJobDto,
    CreateEventDto,
    DispatchKind,
    DispatchMode,
)
from flowcatalyst.outbox.manager import AsyncOutboxManager, OutboxManager
from flowcatalyst.outbox.qualified_code import assert_qualified_code
from flowcatalyst.outbox.tsid import generate as generate_tsid
from flowcatalyst.outbox.types import (
    AsyncOutboxDriver,
    MessageType,
    OutboxDriver,
    OutboxMessage,
    OutboxStatus,
)

__all__ = [
    "CREATE_TABLE_MYSQL",
    "CREATE_TABLE_POSTGRES",
    "DEFAULT_TABLE",
    "AsyncDbApiOutboxDriver",
    "AsyncOutboxDriver",
    "AsyncOutboxManager",
    "CreateAuditLogDto",
    "CreateDispatchJobDto",
    "CreateEventDto",
    "DbApiOutboxDriver",
    "Dialect",
    "DispatchKind",
    "DispatchMode",
    "MessageType",
    "OutboxDriver",
    "OutboxManager",
    "OutboxMessage",
    "OutboxStatus",
    "assert_qualified_code",
    "generate_tsid",
    "insert_statement",
]
