from __future__ import annotations

import json
from dataclasses import FrozenInstanceError
from datetime import UTC, datetime, timedelta, timezone
from decimal import Decimal
from typing import Any

import pytest

from flowcatalyst.outbox import (
    CreateAuditLogDto,
    CreateDispatchJobDto,
    CreateEventDto,
    assert_qualified_code,
)
from flowcatalyst.outbox.dto import encode_json, format_instant

TYPE = "shop:sales:order:placed"


def payload_text(event: CreateEventDto, row_id: str | None = "row1") -> str:
    return encode_json(event.to_payload(row_id))


# ---- event data: the payload rule ----------------------------------------------------------


def test_dict_data_is_written_as_a_string_holding_encoded_json() -> None:
    text = payload_text(CreateEventDto.create(TYPE, {"a": 1}))
    assert '"data":"{\\"a\\":1}"' in text
    assert json.loads(text)["data"] == '{"a":1}'


def test_list_data_is_written_as_a_string_holding_encoded_json() -> None:
    text = payload_text(CreateEventDto.create(TYPE, [1, {"b": 2}]))
    assert json.loads(text)["data"] == '[1,{"b":2}]'
    assert '"data":"[1,{\\"b\\":2}]"' in text


def test_empty_dict_and_list_are_still_encoded() -> None:
    assert json.loads(payload_text(CreateEventDto.create(TYPE, {})))["data"] == "{}"
    assert json.loads(payload_text(CreateEventDto.create(TYPE, [])))["data"] == "[]"


def test_str_scalar_is_written_as_the_json_value_itself() -> None:
    text = payload_text(CreateEventDto.create(TYPE, "hello"))
    assert '"data":"hello"' in text
    assert json.loads(text)["data"] == "hello"  # not '"hello"'


def test_number_bool_none_scalars_are_written_as_json_values() -> None:
    cases: list[tuple[Any, str]] = [
        (42, '"data":42'),
        (1.5, '"data":1.5'),
        (True, '"data":true'),
        (False, '"data":false'),
        (None, '"data":null'),
        (0, '"data":0'),
        ("", '"data":""'),
    ]
    for value, fragment in cases:
        text = payload_text(CreateEventDto.create(TYPE, value))
        assert fragment in text, (value, text)
        assert json.loads(text)["data"] == value


def test_a_string_that_looks_like_an_object_is_written_as_that_string() -> None:
    # Known cost: the platform unwraps it at ingest, so it arrives as the object.
    text = payload_text(CreateEventDto.create(TYPE, '{"a":1}'))
    assert json.loads(text)["data"] == '{"a":1}'


def test_non_ascii_and_escapes_survive() -> None:
    event = CreateEventDto.create(TYPE, {"name": 'Zoë "q" \n ✓'})
    decoded = json.loads(json.loads(payload_text(event))["data"])
    assert decoded == {"name": 'Zoë "q" \n ✓'}
    assert "Zoë" in payload_text(event)  # not \u-escaped, like JSON.stringify


@pytest.mark.parametrize(
    "bad",
    [
        float("nan"),
        float("inf"),
        float("-inf"),
        {"a": float("nan")},
        [float("inf")],
        b"bytes",
        {"when": datetime(2026, 1, 1, tzinfo=UTC)},
        Decimal("1.5"),
        {1, 2},
        object(),
        {(1, 2): "tuple key"},
        "\ud800",
    ],
)
def test_unencodable_data_is_rejected_at_creation(bad: Any) -> None:
    with pytest.raises(ValueError, match="JSON"):
        CreateEventDto.create(TYPE, bad)


def test_circular_data_is_rejected() -> None:
    loop: dict[str, Any] = {}
    loop["self"] = loop
    with pytest.raises(ValueError, match="JSON"):
        CreateEventDto.create(TYPE, loop)


def test_later_mutation_of_the_input_does_not_change_the_payload() -> None:
    data = {"a": 1}
    event = CreateEventDto.create(TYPE, data)
    data["a"] = 2
    assert json.loads(payload_text(event))["data"] == '{"a":1}'
    # ... and a wither keeps what the event was created with.
    assert json.loads(payload_text(event.with_source("s")))["data"] == '{"a":1}'


# ---- event: the rest of the payload --------------------------------------------------------


def test_the_platforms_own_client_code_is_left_out() -> None:
    # Write-path contract section 7: "_platform" is no client's identifier.
    event = CreateEventDto.create(TYPE, {})
    assert "clientCode" not in event.with_client_code("_platform").to_payload("row1")
    assert event.with_client_code("acme").to_payload("row1")["clientCode"] == "acme"
    audit = CreateAuditLogDto.create("Order", "o1", "place")
    assert "clientCode" not in audit.with_client_code("_platform").to_payload()
    assert audit.with_client_code("acme").to_payload()["clientCode"] == "acme"


def test_event_payload_members_and_order() -> None:
    event = (
        CreateEventDto.create(TYPE, {"a": 1})
        .with_source("shop:sales")
        .with_subject("sales.order.o1")
        .with_correlation_id("c1")
        .with_causation_id("k1")
        .with_message_group("g")
        .with_client_code("acme")
        .with_context_data([("principalId", "u1")])
        .with_context_data({"executionId": "e1"})
    )
    p = event.to_payload("row1")
    assert list(p) == [
        "specVersion",
        "type",
        "source",
        "subject",
        "data",
        "correlationId",
        "causationId",
        "deduplicationId",
        "messageGroup",
        "clientCode",
        "contextData",
    ]
    assert p["specVersion"] == "1.0"
    assert p["contextData"] == [
        {"key": "principalId", "value": "u1"},
        {"key": "executionId", "value": "e1"},
    ]


def test_none_members_are_left_out() -> None:
    p = CreateEventDto.create(TYPE, {}).to_payload()
    assert list(p) == ["specVersion", "type", "data"]  # no deduplicationId without a row id


def test_deduplication_id_defaults_to_the_row_id() -> None:
    event = CreateEventDto.create(TYPE, {"a": 1})
    assert event.to_payload("row-1")["deduplicationId"] == "row-1"


def test_explicit_deduplication_id_wins_and_a_blank_one_does_not() -> None:
    event = CreateEventDto.create(TYPE, {})
    assert event.with_deduplication_id("mine").to_payload("row-1")["deduplicationId"] == "mine"
    assert event.with_deduplication_id("  ").to_payload("row-1")["deduplicationId"] == "row-1"


@pytest.mark.parametrize("code", ["order", "a:b", "a:b:c", "a:b:c:d:e", "a::c:d", "a:b:c: ", ""])
def test_unqualified_event_type_is_rejected(code: str) -> None:
    with pytest.raises(ValueError, match="fully qualified"):
        CreateEventDto.create(code, {})
    with pytest.raises(ValueError, match="fully qualified"):
        CreateEventDto(type=code, data={})


def test_qualified_code_helper() -> None:
    assert_qualified_code("fulfil-go:fulfilment:part:create-pick", "x")
    with pytest.raises(ValueError, match="Dispatch job code 'a' must be"):
        assert_qualified_code("a", "Dispatch job code")


def test_event_is_immutable_and_withers_return_copies() -> None:
    base = CreateEventDto.create(TYPE, {})
    changed = base.with_source("s")
    assert base.source is None
    assert changed.source == "s"
    with pytest.raises(FrozenInstanceError):
        base.source = "x"  # type: ignore[misc]
    with pytest.raises(TypeError):
        base.headers["a"] = "b"  # type: ignore[index]


def test_headers_merge() -> None:
    event = CreateEventDto.create(TYPE, {}).with_headers({"a": "1"}).with_headers({"b": "2"})
    assert dict(event.headers) == {"a": "1", "b": "2"}


# ---- audit log -------------------------------------------------------------------------------


def test_audit_payload() -> None:
    at = datetime(2026, 10, 8, 10, 15, 30, 123456, tzinfo=UTC)
    audit = (
        CreateAuditLogDto.create("Order", "ord_1", "place-order")
        .with_operation_data({"customer": "Acme", "lines": 2})
        .with_principal_id("prn_1")
        .with_performed_at(at)
        .with_source("shop:sales")
        .with_correlation_id("c1")
        .with_application_code("shop")
        .with_client_code("acme")
        .with_metadata({"k": "v"})
    )
    p = audit.to_payload()
    assert p == {
        "entityType": "Order",
        "entityId": "ord_1",
        "operation": "place-order",
        "operationData": '{"customer":"Acme","lines":2}',
        "principalId": "prn_1",
        "performedAt": "2026-10-08T10:15:30.123Z",
        "source": "shop:sales",
        "correlationId": "c1",
        "applicationCode": "shop",
        "clientCode": "acme",
        "metadata": {"k": "v"},
    }
    assert list(p)[:4] == ["entityType", "entityId", "operation", "operationData"]


def test_audit_defaults_performed_at_and_omits_empties() -> None:
    p = CreateAuditLogDto.create("Order", "o1", "create").to_payload()
    assert set(p) == {"entityType", "entityId", "operation", "performedAt"}
    assert abs(datetime.fromisoformat(p["performedAt"]) - datetime.now(UTC)) < timedelta(seconds=5)


def test_audit_empty_operation_data_is_still_written() -> None:
    p = CreateAuditLogDto.create("Order", "o1", "create").with_operation_data({}).to_payload()
    assert p["operationData"] == "{}"


def test_audit_performed_at_must_be_aware_and_is_converted_to_utc() -> None:
    with pytest.raises(ValueError, match="timezone"):
        CreateAuditLogDto.create("A", "1", "x").with_performed_at(datetime(2026, 1, 1))
    plus2 = datetime(2026, 1, 1, 12, 0, tzinfo=timezone(timedelta(hours=2)))
    assert format_instant(plus2) == "2026-01-01T10:00:00.000Z"


def test_audit_rejects_unencodable_operation_data() -> None:
    with pytest.raises(ValueError, match="JSON"):
        CreateAuditLogDto.create("A", "1", "x").with_operation_data({"a": float("nan")})


# ---- dispatch job ---------------------------------------------------------------------------


def job() -> CreateDispatchJobDto:
    return CreateDispatchJobDto.create(
        "order-service", "shop:orders:order:process", "https://x.example/hook", {"id": 1}, "pool-1"
    )


def test_dispatch_job_payload_defaults() -> None:
    assert job().to_payload() == {
        "source": "order-service",
        "code": "shop:orders:order:process",
        "targetUrl": "https://x.example/hook",
        "payload": '{"id":1}',
        "payloadContentType": "application/json",
        "dispatchPoolId": "pool-1",
        "dataOnly": True,
        "timeoutSeconds": 30,
        "maxRetries": 5,
    }


def test_dispatch_job_of_defaults() -> None:
    j = CreateDispatchJobDto.of("shop:billing:export", "https://x.example/hook")
    assert j.to_payload() == {
        "kind": "TASK",
        "code": "shop:billing:export",
        "source": "shop",
        "targetUrl": "https://x.example/hook",
        "payload": "{}",
        "payloadContentType": "application/json",
        "dataOnly": False,
    }
    assert list(j.with_id("j1").to_payload()) == [
        "id", "kind", "code", "source", "targetUrl", "payload", "payloadContentType", "dataOnly"
    ]  # fmt: skip
    # `of` takes a three-segment code; `create` still requires four.
    CreateDispatchJobDto.of("shop:notify", "https://x").validate()
    with pytest.raises(ValueError, match="fully qualified"):
        CreateDispatchJobDto.create("s", "shop:notify", "https://x", {}, "p")


def test_dispatch_job_create_defaults_are_unchanged() -> None:
    p = CreateDispatchJobDto.create("s", "a:b:c:d", "https://x", "t", "pool").to_payload()
    assert p["dataOnly"] is True
    assert p["timeoutSeconds"] == 30
    assert p["maxRetries"] == 5
    assert "kind" not in p
    assert "id" not in p


def test_dispatch_job_of_withers() -> None:
    p = (
        CreateDispatchJobDto.of("shop:x", "https://x")
        .with_kind("EVENT")
        .with_platform_client_id("clt_1")
        .with_subscription_id("sub_1")
        .with_service_account_id("sa_1")
        .with_descriptor("d")
        .with_queue(" high_priority ")
        .with_timeout_seconds(15)
        .with_max_retries(4)
        .to_payload()
    )
    assert p["kind"] == "EVENT"
    assert p["clientId"] == "clt_1"
    assert p["subscriptionId"] == "sub_1"
    assert p["serviceAccountId"] == "sa_1"
    assert p["descriptor"] == "d"
    assert p["queue"] == "HIGH_PRIORITY"
    assert (p["timeoutSeconds"], p["maxRetries"]) == (15, 4)


def test_dispatch_job_string_payload_is_sent_as_is() -> None:
    j = CreateDispatchJobDto.create("s", "a:b:c:d", "https://x", "plain text", "p")
    assert j.payload == "plain text"


def test_dispatch_job_every_optional_member() -> None:
    j = (
        job()
        .with_subject("sub")
        .with_correlation_id("c")
        .with_event_id("e")
        .with_metadata("tenant", "acme")
        .with_metadata({"attempt": "1"})
        .with_payload_content_type("text/plain")
        .with_data_only(False)
        .with_message_group("g")
        .with_mode("BLOCK_ON_ERROR")
        .with_sequence(2)
        .with_timeout_seconds(60)
        .with_max_retries(1)
        .with_idempotency_key("k")
        .with_external_id("x")
        .with_connection_id("con_1")
        .with_queue("HIGH_PRIORITY")
    )
    p = j.to_payload()
    assert p["metadata"] == [{"key": "tenant", "value": "acme"}, {"key": "attempt", "value": "1"}]
    assert p["mode"] == "BLOCK_ON_ERROR"
    assert p["dataOnly"] is False
    assert p["timeoutSeconds"] == 60
    assert p["queue"] == "HIGH_PRIORITY"
    assert p["idempotencyKey"] == "k"


def test_dispatch_metadata_existing_key_keeps_its_place() -> None:
    j = job().with_metadata("a", "1").with_metadata("b", "2").with_metadata("a", "3")
    assert j.metadata_pairs == (("a", "3"), ("b", "2"))
    assert j.metadata == {"a": "3", "b": "2"}


def test_dispatch_job_code_must_be_qualified() -> None:
    with pytest.raises(ValueError, match="Dispatch job code 'orders' must be"):
        CreateDispatchJobDto.create("s", "orders", "https://x", {}, "p")


def test_dispatch_job_is_immutable() -> None:
    base = job()
    base.with_mode("IMMEDIATE")
    assert base.mode is None
    with pytest.raises(FrozenInstanceError):
        base.mode = "IMMEDIATE"  # type: ignore[misc]
