"""The shared outbox vectors, read in place from the Go SDK's pinned copy (never copied here).

Same comparison rule as the Go and TypeScript SDKs: payloads compare as parsed JSON values, and a
JSON document carried inside a string (an event's ``data``, an audit row's ``operationData``)
compares as its parsed value. As TypeScript does, EVENT rows are also held to the vector's exact
``payloadText`` (the dict form encodes ``data`` as a string, so the bytes match Java's).

DISPATCH_JOB rows are not covered: the vector's jobs are in the Go/Java shape (a caller-chosen id,
``kind``, ``subscriptionId``, ``descriptor``, three-segment codes such as ``shop:notify``, a
``dataOnly`` default of false), none of which the TypeScript-shaped ``CreateDispatchJobDto`` this
SDK mirrors can express. Their payloads are pinned in ``test_outbox_dto.py`` instead.
"""

from __future__ import annotations

import contextlib
import json
import re
from datetime import datetime
from pathlib import Path
from typing import Any

import pytest

from flowcatalyst.outbox import (
    CreateAuditLogDto,
    CreateEventDto,
    OutboxManager,
    OutboxMessage,
)
from flowcatalyst.outbox import tsid as tsid_module

VECTOR = Path(__file__).resolve().parents[5] / "pkg/fcsdk/outbox/testdata/conformance/outbox.json"

pytestmark = pytest.mark.skipif(
    not VECTOR.exists(), reason=f"shared vector not present ({VECTOR}); split-repository build"
)


def load_cases() -> list[dict[str, Any]]:
    if not VECTOR.exists():
        return []
    return json.loads(VECTOR.read_text("utf-8"))["cases"]  # type: ignore[no-any-return]


CASES = load_cases()


def build_event(ev: dict[str, Any], ctx: dict[str, Any]) -> CreateEventDto:
    seg = ev["type"].split(":")
    data = {k: v for k, v in ev["fields"].items() if v is not None}
    dto = (
        CreateEventDto.create(ev["type"], data)
        .with_source(f"{seg[0]}:{seg[1]}")
        .with_subject(f"{seg[1]}.{seg[2]}.{ev['subjectId']}")
        .with_message_group(ev.get("messageGroup") or f"{seg[1]}:{seg[2]}:{ev['subjectId']}")
    )
    if ctx.get("correlation"):
        dto = dto.with_correlation_id(ctx["correlation"])
    if ctx.get("causation"):
        dto = dto.with_causation_id(ctx["causation"])
    if ctx.get("client"):
        dto = dto.with_client_code(ctx["client"])
    context: list[tuple[str, str]] = []
    if ctx.get("principal"):
        context.append(("principalId", ctx["principal"]))
    if ctx.get("execution"):
        context.append(("executionId", ctx["execution"]))
    return dto.with_context_data(context) if context else dto


def build_audit(case: dict[str, Any]) -> CreateAuditLogDto:
    audit, ctx = case["audit"], case["context"]
    dto = CreateAuditLogDto.create(audit["entityType"], audit["entityId"], audit["operation"])
    dto = dto.with_performed_at(datetime.fromisoformat(case["now"])).with_source(audit["source"])
    if audit.get("data") is not None:
        dto = dto.with_operation_data(audit["data"])
    for method, key in (
        ("with_principal_id", "principal"),
        ("with_correlation_id", "correlation"),
        ("with_application_code", "application"),
        ("with_client_code", "client"),
    ):
        if ctx.get(key):
            dto = getattr(dto, method)(ctx[key])
    return dto


def canonical(payload: dict[str, Any]) -> dict[str, Any]:
    out = dict(payload)
    for key in ("data", "operationData"):
        if isinstance(out.get(key), str):
            with contextlib.suppress(ValueError):
                out[key] = json.loads(out[key])
    if isinstance(out.get("performedAt"), str):  # an instant: ".000Z" and "Z" are the same one
        out["performedAt"] = datetime.fromisoformat(out["performedAt"]).timestamp()
    return out


def compact(payload: dict[str, Any]) -> str:
    return json.dumps(payload, ensure_ascii=False, separators=(",", ":"))


class Recorder:
    def __init__(self) -> None:
        self.rows: list[OutboxMessage] = []

    def insert(self, message: OutboxMessage) -> None:
        self.rows.append(message)

    def insert_batch(self, messages: list[OutboxMessage]) -> None:
        self.rows.extend(messages)


@pytest.mark.parametrize("case", CASES, ids=[c["name"][:60] for c in CASES])
def test_event_payloads_match_the_vector_exactly(case: dict[str, Any]) -> None:
    want = [r for r in case["rows"] if r["type"] == "EVENT"]
    assert len(want) == len(case["events"])
    for ev, row in zip(case["events"], want, strict=True):
        dto = build_event(ev, case["context"])
        # The row id the vector pins is the event id; the default dedup id is that row id.
        payload = dto.to_payload(ev["eventId"])
        assert compact(payload) == row["payloadText"]
        assert canonical(payload) == canonical(row["payload"])
        assert len(row["payloadText"].encode("utf-8")) == row["payload_size"]
        # An explicit value is written as given.
        explicit = dto.with_deduplication_id(ev["eventId"]).to_payload("another-row")
        assert compact(explicit) == row["payloadText"]


@pytest.mark.parametrize("case", CASES, ids=[c["name"][:60] for c in CASES])
def test_rows_match_the_vector(case: dict[str, Any], monkeypatch: pytest.MonkeyPatch) -> None:
    # Event rows get the vector's event ids; later rows (the audit row) get real TSIDs.
    queue: list[str] = [ev["eventId"] for ev in case["events"]]
    real = tsid_module.generate
    monkeypatch.setattr(tsid_module, "generate", lambda: queue.pop(0) if queue else real())
    now = datetime.fromisoformat(case["now"])
    rec = Recorder()
    mgr = OutboxManager(rec, case["context"]["client"], clock=lambda: now)
    mgr.create_events([build_event(ev, case["context"]) for ev in case["events"]])
    mgr.create_audit_log(build_audit(case))

    wanted = [r for r in case["rows"] if r["type"] in ("EVENT", "AUDIT_LOG")]
    assert [r.type for r in rec.rows] == [w["type"] for w in wanted]
    for got, want in zip(rec.rows, wanted, strict=True):
        if want["id"] == "<tsid>":
            assert re.fullmatch(r"[0-9A-HJKMNP-TV-Z]{13}", got.id)
        else:
            assert got.id == want["id"]
        assert got.message_group == want["message_group"]
        assert got.status == want["status"] == 0
        assert got.client_id == want["client_id"]
        assert got.headers is None
        assert want["headers"] is None
        # created_at: UTC with microseconds in the vector, milliseconds here.
        assert got.created_at.timestamp() == datetime.fromisoformat(want["created_at"]).timestamp()
        assert got.updated_at == got.created_at
        assert got.payload_size == len(got.payload.encode("utf-8"))
        assert canonical(json.loads(got.payload)) == canonical(want["payload"])
        if got.type == "EVENT":
            assert got.payload == want["payloadText"]
            assert got.payload_size == want["payload_size"]


def test_the_vector_has_the_cases_this_test_relies_on() -> None:
    assert len(CASES) >= 4
    assert any(c["events"] and c["audit"].get("data") for c in CASES)
