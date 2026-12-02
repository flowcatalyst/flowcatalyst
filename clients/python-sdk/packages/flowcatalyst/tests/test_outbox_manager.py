from __future__ import annotations

import re
from collections.abc import AsyncGenerator, Iterator
from contextlib import asynccontextmanager
from datetime import UTC, datetime
from typing import Any

import pytest

from flowcatalyst.outbox import (
    AsyncDbApiOutboxDriver,
    AsyncOutboxManager,
    CreateAuditLogDto,
    CreateDispatchJobDto,
    CreateEventDto,
    DbApiOutboxDriver,
    OutboxManager,
    OutboxMessage,
    OutboxStatus,
    insert_statement,
)
from flowcatalyst.outbox import tsid as tsid_module

TYPE = "shop:sales:order:placed"
NOW = datetime(2026, 12, 1, 10, 15, 2, 481000, tzinfo=UTC)

EXPECTED_SQL = (
    "INSERT INTO outbox_messages (\n"
    "  id, type, message_group, payload, status, created_at, updated_at,\n"
    "  client_id, payload_size, headers\n"
    ")\n"
    "VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s)"
)


class FakeCursor:
    def __init__(self, log: list[tuple[str, Any]]) -> None:
        self.log = log
        self.closed = False

    def execute(self, sql: str, params: Any = None) -> None:
        self.log.append(("execute", (sql, params)))

    def executemany(self, sql: str, seq: Any) -> None:
        self.log.append(("executemany", (sql, list(seq))))

    def close(self) -> None:
        self.closed = True
        self.log.append(("close", None))


class FakeConnection:
    def __init__(self) -> None:
        self.log: list[tuple[str, Any]] = []
        self.cursors: list[FakeCursor] = []

    def cursor(self) -> FakeCursor:
        cur = FakeCursor(self.log)
        self.cursors.append(cur)
        return cur

    def commit(self) -> None:  # the driver must never call these
        self.log.append(("commit", None))

    def rollback(self) -> None:
        self.log.append(("rollback", None))


class AsyncFakeCursor:
    def __init__(self, log: list[tuple[str, Any]]) -> None:
        self.log = log

    async def execute(self, sql: str, params: Any = None) -> None:
        self.log.append(("execute", (sql, params)))

    async def executemany(self, sql: str, seq: Any) -> None:
        self.log.append(("executemany", (sql, list(seq))))


class AsyncFakeConnection:
    def __init__(self) -> None:
        self.log: list[tuple[str, Any]] = []

    @asynccontextmanager
    async def cursor(self) -> AsyncGenerator[AsyncFakeCursor]:
        yield AsyncFakeCursor(self.log)

    async def commit(self) -> None:
        self.log.append(("commit", None))


class Recording:
    def __init__(self) -> None:
        self.rows: list[OutboxMessage] = []

    def insert(self, message: OutboxMessage) -> None:
        self.rows.append(message)

    def insert_batch(self, messages: list[OutboxMessage]) -> None:
        self.rows.extend(messages)


class AsyncRecording:
    def __init__(self) -> None:
        self.rows: list[OutboxMessage] = []

    async def insert(self, message: OutboxMessage) -> None:
        self.rows.append(message)

    async def insert_batch(self, messages: list[OutboxMessage]) -> None:
        self.rows.extend(messages)


def message(**over: Any) -> OutboxMessage:
    base: dict[str, Any] = {
        "id": "0ABCDEFGHJKMN",
        "type": "EVENT",
        "message_group": "g",
        "payload": '{"a":1}',
        "status": 0,
        "created_at": NOW,
        "updated_at": NOW,
        "client_id": "acme",
        "payload_size": 7,
        "headers": None,
    }
    base.update(over)
    return OutboxMessage(**base)


# ---- SQL + parameters per dialect ------------------------------------------------------------


def test_insert_statement_is_the_framework_statement_with_percent_s() -> None:
    assert insert_statement() == EXPECTED_SQL
    assert insert_statement("app.outbox_messages").startswith("INSERT INTO app.outbox_messages (")


@pytest.mark.parametrize("bad", ["", "a b", "x;drop table y", "a.b.c", '"quoted"', "1abc"])
def test_insert_statement_rejects_bad_table_names(bad: str) -> None:
    with pytest.raises(ValueError, match="invalid table name"):
        insert_statement(bad)


def test_postgres_params() -> None:
    conn = FakeConnection()
    DbApiOutboxDriver(conn, "postgres").insert(message(headers={"h": "é"}))
    [(op, (sql, params)), (close_op, _)] = conn.log
    assert (op, close_op) == ("execute", "close")
    assert sql == EXPECTED_SQL
    assert params == (
        "0ABCDEFGHJKMN",
        "EVENT",
        "g",
        '{"a":1}',
        0,
        "2026-12-01 10:15:02.481+00:00",
        "2026-12-01 10:15:02.481+00:00",
        "acme",
        7,
        '{"h": "é"}',
    )


def test_mysql_params_have_no_offset() -> None:
    conn = FakeConnection()
    DbApiOutboxDriver(conn, "mysql").insert(message(message_group=None))
    [(_, (sql, params)), _] = conn.log
    assert sql == EXPECTED_SQL
    assert params[2] is None
    assert params[5] == params[6] == "2026-12-01 10:15:02.481"
    assert params[9] is None


def test_timestamps_are_converted_to_utc_and_truncated_to_milliseconds() -> None:
    from datetime import timedelta, timezone

    local = datetime(2026, 12, 1, 12, 15, 2, 481999, tzinfo=timezone(timedelta(hours=2)))
    conn = FakeConnection()
    DbApiOutboxDriver(conn, "mysql").insert(message(created_at=local, updated_at=local))
    assert conn.log[0][1][1][5] == "2026-12-01 10:15:02.481"


def test_batch_uses_executemany_once() -> None:
    conn = FakeConnection()
    DbApiOutboxDriver(conn, "postgres").insert_batch([message(id="a"), message(id="b")])
    [(op, (sql, rows)), _] = conn.log
    assert op == "executemany"
    assert sql == EXPECTED_SQL
    assert [r[0] for r in rows] == ["a", "b"]


def test_empty_batch_touches_nothing() -> None:
    conn = FakeConnection()
    DbApiOutboxDriver(conn, "postgres").insert_batch([])
    assert conn.log == []
    assert conn.cursors == []


def test_a_cursor_is_used_as_is_and_not_closed() -> None:
    log: list[tuple[str, Any]] = []
    cur = FakeCursor(log)
    DbApiOutboxDriver(cur, "postgres").insert(message())
    assert [op for op, _ in log] == ["execute"]
    assert not cur.closed


def test_driver_never_commits_or_rolls_back() -> None:
    conn = FakeConnection()
    driver = DbApiOutboxDriver(conn, "postgres")
    driver.insert(message())
    driver.insert_batch([message(), message()])
    assert {op for op, _ in conn.log} == {"execute", "executemany", "close"}


def test_cursor_is_closed_when_the_insert_fails() -> None:
    class Boom(FakeCursor):
        def execute(self, sql: str, params: Any = None) -> None:
            raise RuntimeError("db down")

    class BoomConn(FakeConnection):
        def cursor(self) -> FakeCursor:
            cur = Boom(self.log)
            self.cursors.append(cur)
            return cur

    conn = BoomConn()
    with pytest.raises(RuntimeError, match="db down"):
        DbApiOutboxDriver(conn, "postgres").insert(message())
    assert conn.cursors[0].closed


def test_bad_dialect_and_table() -> None:
    with pytest.raises(ValueError, match="dialect"):
        DbApiOutboxDriver(FakeConnection(), "sqlite")  # type: ignore[arg-type]
    with pytest.raises(ValueError, match="table"):
        DbApiOutboxDriver(FakeConnection(), "postgres", table="x y")
    with pytest.raises(ValueError, match="dialect"):
        AsyncDbApiOutboxDriver(AsyncFakeConnection(), "oracle")  # type: ignore[arg-type]


def test_custom_table_in_sql() -> None:
    conn = FakeConnection()
    DbApiOutboxDriver(conn, "mysql", table="app.fc_outbox").insert(message())
    assert conn.log[0][1][0].startswith("INSERT INTO app.fc_outbox (")


# ---- manager -----------------------------------------------------------------------------------


@pytest.fixture
def ids(monkeypatch: pytest.MonkeyPatch) -> Iterator[list[str]]:
    seq = iter(f"0000000000{n:03d}" for n in range(100))
    issued: list[str] = []

    def fake() -> str:
        value = next(seq)
        issued.append(value)
        return value

    monkeypatch.setattr(tsid_module, "generate", fake)
    yield issued


def make(rec: Recording | None = None) -> tuple[OutboxManager, Recording]:
    rec = rec or Recording()
    return OutboxManager(rec, "client-1", clock=lambda: NOW), rec


def test_create_event_row(ids: list[str]) -> None:
    mgr, rec = make()
    event = CreateEventDto.create(TYPE, {"a": 1}).with_message_group("g1").with_headers({"h": "v"})
    row_id = mgr.create_event(event)
    [row] = rec.rows
    assert row_id == row.id == ids[0]
    assert row.type == "EVENT"
    assert row.message_group == "g1"
    assert row.status == OutboxStatus.PENDING == 0
    assert row.client_id == "client-1"
    assert row.created_at == row.updated_at == NOW
    assert row.headers == {"h": "v"}
    assert row.payload_size == len(row.payload.encode("utf-8"))
    assert '"deduplicationId":"' + row_id + '"' in row.payload


def test_payload_size_is_utf8_bytes() -> None:
    mgr, rec = make()
    mgr.create_event(CreateEventDto.create(TYPE, "ünï✓"))
    assert (
        rec.rows[0].payload_size
        == len(rec.rows[0].payload.encode("utf-8"))
        > len(rec.rows[0].payload)
    )


def test_two_identical_events_are_two_rows_with_their_own_dedup_ids(ids: list[str]) -> None:
    mgr, rec = make()
    out = mgr.create_events([CreateEventDto.create(TYPE, {}), CreateEventDto.create(TYPE, {})])
    assert out == ids == [r.id for r in rec.rows]
    assert len({r.id for r in rec.rows}) == 2
    for r in rec.rows:
        assert f'"deduplicationId":"{r.id}"' in r.payload


def test_explicit_dedup_id_is_kept() -> None:
    mgr, rec = make()
    mgr.create_event(CreateEventDto.create(TYPE, {}).with_deduplication_id("mine"))
    assert '"deduplicationId":"mine"' in rec.rows[0].payload


def test_dispatch_job_row() -> None:
    mgr, rec = make()
    job = CreateDispatchJobDto.create("s", "a:b:c:d", "https://x", {}, "p").with_message_group("mg")
    mgr.create_dispatch_job(job)
    mgr.create_dispatch_jobs([job])
    assert [r.type for r in rec.rows] == ["DISPATCH_JOB", "DISPATCH_JOB"]
    assert rec.rows[0].message_group == "mg"
    assert rec.rows[0].headers is None


def test_audit_row_has_no_message_group() -> None:
    mgr, rec = make()
    mgr.create_audit_log(CreateAuditLogDto.create("Order", "o1", "create").with_headers({"h": "1"}))
    mgr.create_audit_logs([CreateAuditLogDto.create("Order", "o2", "create")])
    assert [r.type for r in rec.rows] == ["AUDIT_LOG", "AUDIT_LOG"]
    assert rec.rows[0].message_group is None
    assert rec.rows[0].headers == {"h": "1"}
    assert rec.rows[1].headers is None


def test_empty_batches_write_nothing() -> None:
    mgr, rec = make()
    assert mgr.create_events([]) == []
    assert mgr.create_dispatch_jobs([]) == []
    assert mgr.create_audit_logs([]) == []
    assert rec.rows == []


@pytest.mark.parametrize("client_id", ["", "  "])
def test_client_id_is_required(client_id: str) -> None:
    with pytest.raises(ValueError, match="client_id is required"):
        OutboxManager(Recording(), client_id)
    with pytest.raises(ValueError, match="client_id is required"):
        AsyncOutboxManager(AsyncRecording(), client_id)


def test_real_ids_are_tsids_and_default_clock_is_utc_milliseconds() -> None:
    rec = Recording()
    mgr = OutboxManager(rec, "c")
    row_id = mgr.create_event(CreateEventDto.create(TYPE, {}))
    assert re.fullmatch(r"[0-9A-HJKMNP-TV-Z]{13}", row_id)
    created = rec.rows[0].created_at
    assert created.tzinfo is not None
    assert created.microsecond % 1000 == 0
    assert abs((datetime.now(UTC) - created).total_seconds()) < 5


def test_manager_over_the_dbapi_driver_end_to_end() -> None:
    conn = FakeConnection()
    mgr = OutboxManager(DbApiOutboxDriver(conn, "mysql"), "c1")
    mgr.create_events([CreateEventDto.create(TYPE, {"a": 1}), CreateEventDto.create(TYPE, 5)])
    [(op, (_, rows)), _] = conn.log
    assert op == "executemany"
    assert len(rows) == 2
    assert rows[1][3].endswith('"data":5,"deduplicationId":"' + rows[1][0] + '"}')
    assert "commit" not in {o for o, _ in conn.log}


# ---- async ---------------------------------------------------------------------------------------


async def test_async_manager_with_recording_driver(ids: list[str]) -> None:
    rec = AsyncRecording()
    mgr = AsyncOutboxManager(rec, "c1", clock=lambda: NOW)
    a = await mgr.create_event(CreateEventDto.create(TYPE, {"a": 1}))
    b = await mgr.create_events([CreateEventDto.create(TYPE, [1])])
    c = await mgr.create_dispatch_job(
        CreateDispatchJobDto.create("s", "a:b:c:d", "https://x", {}, "p")
    )
    d = await mgr.create_dispatch_jobs([])
    e = await mgr.create_audit_log(CreateAuditLogDto.create("A", "1", "x"))
    f = await mgr.create_audit_logs([CreateAuditLogDto.create("A", "2", "x")])
    assert [a, *b, c, *d, e, *f] == ids == [r.id for r in rec.rows]
    assert [r.type for r in rec.rows] == [
        "EVENT",
        "EVENT",
        "DISPATCH_JOB",
        "AUDIT_LOG",
        "AUDIT_LOG",
    ]
    assert mgr.driver is rec


async def test_async_dbapi_driver_with_connection() -> None:
    conn = AsyncFakeConnection()
    driver = AsyncDbApiOutboxDriver(conn, "postgres")
    await driver.insert(message())
    await driver.insert_batch([message(id="a"), message(id="b")])
    await driver.insert_batch([])
    assert [op for op, _ in conn.log] == ["execute", "executemany"]
    sql, params = conn.log[0][1]
    assert sql == EXPECTED_SQL
    assert params[5] == "2026-12-01 10:15:02.481+00:00"
    assert [r[0] for r in conn.log[1][1][1]] == ["a", "b"]


async def test_async_dbapi_driver_with_cursor() -> None:
    log: list[tuple[str, Any]] = []
    driver = AsyncDbApiOutboxDriver(AsyncFakeCursor(log), "mysql")
    await driver.insert(message())
    await driver.insert_batch([message()])
    assert [op for op, _ in log] == ["execute", "executemany"]
    assert log[0][1][1][5] == "2026-12-01 10:15:02.481"
