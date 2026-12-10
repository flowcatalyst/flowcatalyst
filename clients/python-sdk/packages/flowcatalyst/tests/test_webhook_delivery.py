from __future__ import annotations

import json
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, cast

import pytest
from pydantic import BaseModel

from flowcatalyst.webhook import ContextEntry, Delivery, DeliveryParseError, parse_delivery

# The example body the console shows for a subscription delivery (copied from
# internal/ui/pages/testdata/event_snippets/delivery.http.golden).
FULL = """{
  "attemptNumber": 1,
  "clientCode": "acme",
  "clientId": "clt_0HZXEQ5Y8JY5Z",
  "data": {
    "orderId": "ord_0HZXEQ5Y8JY5Z",
    "customerId": "0HZXEQ5Y8JY5Z",
    "status": "PLACED",
    "total": 129.95,
    "currency": "EUR",
    "placedAt": "2026-03-14T09:30:00Z",
    "lines": [
      {
        "sku": "SKU-42",
        "quantity": 2,
        "unitPrice": 0
      }
    ],
    "shippingAddress": {
      "street": "string",
      "city": "string",
      "postcode": "string"
    },
    "giftNote": "string",
    "attributes": {
      "key": "string"
    },
    "express": true
  },
  "dataContentType": "application/json",
  "id": "0J0QNBQ5D4XKA",
  "messageGroup": "sales:order:ord_0HZXEQ5Y8JY5Z",
  "source": "orders:sales",
  "subject": "sales.order.ord_0HZXEQ5Y8JY5Z",
  "time": "2026-03-14T09:30:00.000Z",
  "type": "orders:sales:order:placed"
}"""

GOLDEN = (
    Path(__file__).resolve().parents[3].parent.parent
    / "internal/ui/pages/testdata/event_snippets/delivery.http.golden"
)


class Line(BaseModel):
    sku: str
    quantity: int


class Order(BaseModel):
    order_id: str
    status: str
    total: float
    lines: list[Line]


class OrderCamel(BaseModel):
    orderId: str
    status: str


@dataclass
class DcOrder:
    orderId: str
    status: str
    total: float


def test_full_envelope() -> None:
    d = parse_delivery(FULL)
    assert d.id == "0J0QNBQ5D4XKA"
    assert d.type == "orders:sales:order:placed"
    assert d.attempt_number == 1
    assert d.time == datetime(2026, 3, 14, 9, 30, tzinfo=UTC)
    assert d.data_content_type == "application/json"
    assert d.source == "orders:sales"
    assert d.subject == "sales.order.ord_0HZXEQ5Y8JY5Z"
    assert d.message_group == "sales:order:ord_0HZXEQ5Y8JY5Z"
    assert d.client_id == "clt_0HZXEQ5Y8JY5Z"
    assert d.client_code == "acme"
    assert d.correlation_id is None
    data = cast("dict[str, Any]", d.data)
    assert data["status"] == "PLACED"
    assert data["lines"][0]["sku"] == "SKU-42"
    assert d.context_data == ()


def test_context_data() -> None:
    body = json.loads(FULL)
    body["contextData"] = [
        {"key": "sourceEventId", "value": "legacy-42"},
        {"key": "tenant", "value": "acme"},
        {"key": "sourceEventId", "value": "legacy-43"},
        {"key": "empty", "value": "", "extra": 1},
    ]
    d = parse_delivery(json.dumps(body), OrderCamel)
    assert d.context_data == (
        ContextEntry(key="sourceEventId", value="legacy-42"),
        ContextEntry(key="tenant", value="acme"),
        ContextEntry(key="sourceEventId", value="legacy-43"),
        ContextEntry(key="empty", value=""),
    )
    assert d.context_value("sourceEventId") == "legacy-42"
    assert d.context_value("empty") == ""
    assert d.context_value("missing") is None
    assert d.data is not None and d.data.status == "PLACED"
    dumped = d.model_dump(by_alias=True, mode="json")
    assert dumped["contextData"][0] == {"key": "sourceEventId", "value": "legacy-42"}
    assert parse_delivery(json.dumps(dumped)).context_data == d.context_data


@pytest.mark.parametrize("extra", ["", ',"contextData":null', ',"contextData":[]'])
def test_context_data_absent_null_or_empty_is_empty(extra: str) -> None:
    d = parse_delivery('{"id":"j","type":"t","attemptNumber":1' + extra + "}")
    assert d.context_data == ()
    assert d.context_value("sourceEventId") is None
    assert "contextData" not in d.model_dump(by_alias=True)


def test_golden_snippet_still_parses() -> None:
    if not GOLDEN.exists():
        pytest.skip("golden file not present (split-repository build)")
    body = GOLDEN.read_text("utf-8").split("\n\n", 1)[1]
    assert parse_delivery(body) == parse_delivery(FULL)


def test_bytes_and_str_bodies_agree() -> None:
    assert parse_delivery(FULL.encode()) == parse_delivery(FULL)


def test_minimal_envelope() -> None:
    d = parse_delivery(b'{"id":"j1","type":"a:b:c:d","attemptNumber":3}')
    assert (d.id, d.type, d.attempt_number) == ("j1", "a:b:c:d", 3)
    assert d.time is None
    assert d.data is None
    for name in (
        "data_content_type",
        "source",
        "subject",
        "correlation_id",
        "message_group",
        "client_id",
        "client_code",
    ):
        assert getattr(d, name) is None


def test_nulls_are_absent() -> None:
    body = {
        "id": "j1",
        "type": "t",
        "attemptNumber": 1,
        "time": None,
        "dataContentType": None,
        "source": None,
        "subject": None,
        "correlationId": None,
        "messageGroup": None,
        "clientId": None,
        "clientCode": None,
        "data": None,
    }
    d = parse_delivery(json.dumps(body))
    assert d == parse_delivery('{"id":"j1","type":"t","attemptNumber":1}')


def test_unknown_members_are_ignored() -> None:
    d = parse_delivery('{"id":"j1","type":"t","attemptNumber":1,"future":{"x":1},"data":5}')
    assert d.data == 5
    assert not hasattr(d, "future")


def test_data_is_any_json_value() -> None:
    for value in (5, "text", True, [1, 2], {"a": None}, 1.5):
        d = parse_delivery(json.dumps({"id": "j", "type": "t", "attemptNumber": 1, "data": value}))
        assert d.data == value
        assert type(d.data) is type(value)


def test_non_json_payload_arrives_as_a_string() -> None:
    d = parse_delivery('{"id":"j","type":"t","attemptNumber":1,"data":"not json {"}')
    assert d.data == "not json {"


def test_empty_object_data_is_kept() -> None:
    d = parse_delivery('{"id":"j","type":"t","attemptNumber":1,"data":{}}')
    assert d.data == {}


@pytest.mark.parametrize(
    "body",
    [
        b"",
        b"not json",
        b"\xff\xfe\x00",
        b'{"id":"j"',
        b"NaN",
        b'{"id":"j","type":"t","attemptNumber":NaN}',
        b"[]",
        b'"str"',
        b"null",
        b"42",
        b'{"type":"t","attemptNumber":1}',
        b'{"id":"j","attemptNumber":1}',
        b'{"id":1,"type":"t","attemptNumber":1}',
        b'{"id":"j","type":["t"],"attemptNumber":1}',
        b'{"id":null,"type":"t","attemptNumber":1}',
        b'{"id":"j","type":"t"}',
        b'{"id":"j","type":"t","attemptNumber":"1"}',
        b'{"id":"j","type":"t","attemptNumber":1.5}',
        b'{"id":"j","type":"t","attemptNumber":1.0}',
        b'{"id":"j","type":"t","attemptNumber":true}',
        b'{"id":"j","type":"t","attemptNumber":0}',
        b'{"id":"j","type":"t","attemptNumber":null}',
        b'{"id":"j","type":"t","attemptNumber":1,"time":"yesterday"}',
        b'{"id":"j","type":"t","attemptNumber":1,"time":1700000000}',
        b'{"id":"j","type":"t","attemptNumber":1,"source":5}',
        b'{"id":"j","type":"t","attemptNumber":1,"clientCode":false}',
        b'{"id":"j","type":"t","attemptNumber":1,"contextData":{"key":"a","value":"b"}}',
        b'{"id":"j","type":"t","attemptNumber":1,"contextData":"x"}',
        b'{"id":"j","type":"t","attemptNumber":1,"contextData":["a"]}',
        b'{"id":"j","type":"t","attemptNumber":1,"contextData":[null]}',
        b'{"id":"j","type":"t","attemptNumber":1,"contextData":[{"key":"a"}]}',
        b'{"id":"j","type":"t","attemptNumber":1,"contextData":[{"key":"a","value":1}]}',
        b'{"id":"j","type":"t","attemptNumber":1,"contextData":[{"key":null,"value":"b"}]}',
    ],
)
def test_malformed_bodies_raise_delivery_parse_error(body: bytes) -> None:
    with pytest.raises(DeliveryParseError) as info:
        parse_delivery(body)
    assert isinstance(info.value, ValueError)
    assert str(info.value)


def test_deeply_nested_body_is_a_parse_error() -> None:
    with pytest.raises(DeliveryParseError):
        parse_delivery("[" * 100000)


def test_error_message_names_the_member() -> None:
    with pytest.raises(DeliveryParseError, match="id"):
        parse_delivery(b'{"type":"t","attemptNumber":1}')
    with pytest.raises(DeliveryParseError, match="attemptNumber"):
        parse_delivery(b'{"id":"j","type":"t","attemptNumber":0}')


def test_data_type_pydantic_model() -> None:
    d: Delivery[OrderCamel] = parse_delivery(FULL, OrderCamel)
    assert isinstance(d.data, OrderCamel)
    assert d.data.orderId == "ord_0HZXEQ5Y8JY5Z"
    assert d.data.status == "PLACED"
    assert d.id == "0J0QNBQ5D4XKA"


def test_data_type_nested_model() -> None:
    body = {
        "id": "j",
        "type": "t",
        "attemptNumber": 1,
        "data": {
            "order_id": "o1",
            "status": "S",
            "total": 2,
            "lines": [{"sku": "A", "quantity": 1}],
        },
    }
    d = parse_delivery(json.dumps(body), Order)
    assert d.data is not None
    assert d.data.lines[0].sku == "A"
    assert d.data.total == 2.0


def test_data_type_dataclass() -> None:
    d = parse_delivery(FULL, DcOrder)
    assert d.data == DcOrder(orderId="ord_0HZXEQ5Y8JY5Z", status="PLACED", total=129.95)


def test_data_type_builtin_generics_and_scalars() -> None:
    lst = parse_delivery('{"id":"j","type":"t","attemptNumber":1,"data":[1,2,3]}', list[int])
    assert lst.data == [1, 2, 3]
    txt = parse_delivery('{"id":"j","type":"t","attemptNumber":1,"data":"hi"}', str)
    assert txt.data == "hi"


def test_data_type_with_absent_data_gives_none() -> None:
    d = parse_delivery('{"id":"j","type":"t","attemptNumber":1}', Order)
    assert d.data is None


@pytest.mark.parametrize(
    ("data", "data_type"),
    [
        ('{"orderId":"o"}', OrderCamel),  # status missing
        ('{"orderId":1,"status":"S"}', OrderCamel),
        ('"text"', OrderCamel),
        ("[1]", OrderCamel),
        ('"text"', DcOrder),
        ('{"orderId":"o","status":"S"}', DcOrder),
        ('["a"]', list[int]),
        ("5", list[int]),
    ],
)
def test_data_not_matching_data_type(data: str, data_type: Any) -> None:
    with pytest.raises(DeliveryParseError, match="data"):
        parse_delivery('{"id":"j","type":"t","attemptNumber":1,"data":' + data + "}", data_type)


def test_delivery_is_immutable() -> None:
    d = parse_delivery(FULL)
    with pytest.raises(Exception, match="frozen"):
        d.id = "x"  # type: ignore[misc]


def test_construct_by_field_name() -> None:
    d = Delivery[dict[str, int]](id="j", type="t", attempt_number=2, data={"a": 1})
    assert d.attempt_number == 2
    assert d.model_dump(by_alias=True, exclude_none=True) == {
        "id": "j",
        "type": "t",
        "attemptNumber": 2,
        "data": {"a": 1},
    }
