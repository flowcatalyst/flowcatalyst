"""Writes through both managers into a real, throwaway Postgres cluster.

Skipped unless a Postgres server install is found (a directory holding ``initdb``, ``pg_ctl`` and
``postgres``: ``$FC_TEST_PG_BIN``, else the directory of ``pg_ctl`` on PATH; a client-only libpq
install does not qualify) and ``psycopg`` (3) is installed (``pip install "psycopg[binary]"``).
The cluster is created and started by the fixture in a temporary directory on a free loopback
port (TCP only) and stopped afterwards; no existing Postgres is touched.
"""

from __future__ import annotations

import json
import os
import shutil
import socket
import subprocess
from collections.abc import Iterator
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

import pytest

from flowcatalyst.outbox import (
    CREATE_TABLE_POSTGRES,
    AsyncDbApiOutboxDriver,
    AsyncOutboxManager,
    CreateAuditLogDto,
    CreateDispatchJobDto,
    CreateEventDto,
    DbApiOutboxDriver,
    OutboxManager,
)

psycopg = pytest.importorskip("psycopg")

pytestmark = pytest.mark.integration

TYPE = "shop:sales:order:placed"


def _free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def _pg_bin() -> Path | None:
    candidates = [os.environ.get("FC_TEST_PG_BIN"), None]
    for explicit in candidates:
        found = shutil.which("pg_ctl", path=explicit) if explicit else shutil.which("pg_ctl")
        if found and all((Path(found).parent / n).exists() for n in ("initdb", "postgres")):
            return Path(found).parent
    return None


@pytest.fixture(scope="module")
def dsn(tmp_path_factory: pytest.TempPathFactory) -> Iterator[str]:
    bin_dir = _pg_bin()
    if bin_dir is None:
        pytest.skip("no Postgres server install (initdb + pg_ctl + postgres) found")
    initdb, pg_ctl = str(bin_dir / "initdb"), str(bin_dir / "pg_ctl")
    base: Path = tmp_path_factory.mktemp("pg")
    data = base / "data"
    port = _free_port()
    subprocess.run(  # noqa: S603
        [initdb, "-D", str(data), "-U", "fc", "-A", "trust", "--no-sync"],
        check=True,
        capture_output=True,
    )
    options = f"-p {port} -c listen_addresses=127.0.0.1 -c unix_socket_directories= -c fsync=off"
    subprocess.run(  # noqa: S603
        [pg_ctl, "-D", str(data), "-l", str(base / "pg.log"), "-w", "-o", options, "start"],
        check=True,
        capture_output=True,
    )
    try:
        yield f"host=127.0.0.1 port={port} user=fc dbname=postgres"
    finally:
        subprocess.run([pg_ctl, "-D", str(data), "-m", "immediate", "stop"], check=False)  # noqa: S603


@pytest.fixture
def conn(dsn: str) -> Iterator[Any]:
    with psycopg.connect(dsn) as setup:
        setup.execute("DROP TABLE IF EXISTS outbox_messages")
        setup.execute(CREATE_TABLE_POSTGRES)
        setup.execute("DROP TABLE IF EXISTS orders")
        setup.execute("CREATE TABLE orders (id TEXT PRIMARY KEY)")
    c = psycopg.connect(dsn)  # autocommit off: the caller owns the transaction
    try:
        yield c
    finally:
        c.close()


def rows(c: Any, where: str = "TRUE") -> list[dict[str, Any]]:
    with c.cursor(row_factory=psycopg.rows.dict_row) as cur:
        cur.execute(f"SELECT * FROM outbox_messages WHERE {where} ORDER BY id")  # noqa: S608
        return list(cur.fetchall())


def count(dsn: str) -> int:
    with psycopg.connect(dsn) as other:  # a second session sees only committed rows
        return int(other.execute("SELECT count(*) FROM outbox_messages").fetchone()[0])


def write_everything(outbox: OutboxManager) -> dict[str, str]:
    ids = {
        "dict": outbox.create_event(CreateEventDto.create(TYPE, {"a": 1, "n": "Zoë"})),
        "str": outbox.create_event(CreateEventDto.create(TYPE, "hello")),
        "int": outbox.create_event(CreateEventDto.create(TYPE, 42)),
        "none": outbox.create_event(CreateEventDto.create(TYPE, None)),
        "list": outbox.create_event(
            CreateEventDto.create(TYPE, [1, 2]).with_headers({"h": "v"}).with_message_group("g")
        ),
        "job": outbox.create_dispatch_job(
            CreateDispatchJobDto.create("s", "a:b:c:d", "https://x.example/h", {"k": 1}, "pool")
        ),
        "audit": outbox.create_audit_log(
            CreateAuditLogDto.create("Order", "o1", "create").with_operation_data({"x": 1})
        ),
    }
    ids["batch1"], ids["batch2"] = outbox.create_events(
        [CreateEventDto.create(TYPE, {"b": 1}), CreateEventDto.create(TYPE, {"b": 2})]
    )
    return ids


def check_rows(c: Any, ids: dict[str, str]) -> None:
    by_id = {r["id"]: r for r in rows(c)}
    assert len(by_id) == 9
    now = datetime.now(UTC)
    for r in by_id.values():
        assert r["status"] == 0
        assert r["retry_count"] == 0
        assert r["client_id"] == "clt_1"
        assert r["error_message"] is None
        assert r["payload_size"] == len(r["payload"].encode("utf-8"))
        assert abs(now - r["created_at"]) < timedelta(seconds=30)  # timestamptz, true UTC instant
        assert r["updated_at"] == r["created_at"]

    def payload(key: str) -> dict[str, Any]:
        return json.loads(by_id[ids[key]]["payload"])  # type: ignore[no-any-return]

    assert payload("dict")["data"] == '{"a":1,"n":"Zoë"}'
    assert payload("str")["data"] == "hello"
    assert payload("int")["data"] == 42
    assert "data" in payload("none")
    assert payload("none")["data"] is None
    assert payload("list")["data"] == "[1,2]"
    assert by_id[ids["list"]]["headers"] == {"h": "v"}  # jsonb
    assert by_id[ids["list"]]["message_group"] == "g"
    assert by_id[ids["dict"]]["headers"] is None
    assert by_id[ids["job"]]["type"] == "DISPATCH_JOB"
    assert by_id[ids["audit"]]["type"] == "AUDIT_LOG"
    assert json.loads(by_id[ids["audit"]]["payload"])["operationData"] == '{"x":1}'
    for key in ("dict", "str", "batch1", "batch2"):
        assert payload(key)["deduplicationId"] == ids[key]


def test_sync_rollback_removes_the_rows_and_commit_keeps_them(conn: Any, dsn: str) -> None:
    outbox = OutboxManager(DbApiOutboxDriver(conn, "postgres"), "clt_1")

    conn.execute("INSERT INTO orders VALUES ('rolled-back')")
    write_everything(outbox)
    assert len(rows(conn)) == 9  # visible inside the transaction
    assert count(dsn) == 0  # not committed: the driver did not commit
    conn.rollback()
    assert rows(conn) == []
    assert count(dsn) == 0
    assert conn.execute("SELECT count(*) FROM orders").fetchone()[0] == 0

    conn.execute("INSERT INTO orders VALUES ('kept')")
    ids = write_everything(outbox)
    conn.commit()
    assert count(dsn) == 9
    check_rows(conn, ids)
    assert conn.execute("SELECT count(*) FROM orders").fetchone()[0] == 1


def test_sync_with_a_cursor(conn: Any, dsn: str) -> None:
    with conn.cursor() as cur:
        OutboxManager(DbApiOutboxDriver(cur, "postgres"), "clt_1").create_event(
            CreateEventDto.create(TYPE, {"a": 1})
        )
    conn.commit()
    assert count(dsn) == 1


async def test_async_rollback_removes_the_rows_and_commit_keeps_them(dsn: str, conn: Any) -> None:
    aconn = await psycopg.AsyncConnection.connect(dsn)
    try:
        outbox = AsyncOutboxManager(AsyncDbApiOutboxDriver(aconn, "postgres"), "clt_1")

        await outbox.create_events([CreateEventDto.create(TYPE, {"a": 1})])
        await outbox.create_event(CreateEventDto.create(TYPE, "x"))
        await aconn.rollback()
        assert count(dsn) == 0

        ids = {
            "dict": await outbox.create_event(CreateEventDto.create(TYPE, {"a": 1, "n": "Zoë"})),
            "str": await outbox.create_event(CreateEventDto.create(TYPE, "hello")),
            "int": await outbox.create_event(CreateEventDto.create(TYPE, 42)),
            "none": await outbox.create_event(CreateEventDto.create(TYPE, None)),
            "list": await outbox.create_event(
                CreateEventDto.create(TYPE, [1, 2]).with_headers({"h": "v"}).with_message_group("g")
            ),
            "job": await outbox.create_dispatch_job(
                CreateDispatchJobDto.create("s", "a:b:c:d", "https://x.example/h", {"k": 1}, "pool")
            ),
            "audit": await outbox.create_audit_log(
                CreateAuditLogDto.create("Order", "o1", "create").with_operation_data({"x": 1})
            ),
        }
        ids["batch1"], ids["batch2"] = await outbox.create_events(
            [CreateEventDto.create(TYPE, {"b": 1}), CreateEventDto.create(TYPE, {"b": 2})]
        )
        assert count(dsn) == 0
        await aconn.commit()
    finally:
        await aconn.close()
    assert count(dsn) == 9
    check_rows(conn, ids)
