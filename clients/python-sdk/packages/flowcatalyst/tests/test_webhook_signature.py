from __future__ import annotations

import json
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest

from flowcatalyst.webhook import (
    SIGNING_SECRET_ENV_VAR,
    WebhookSignatureError,
    check_delivery_signature,
    compute_signature,
    verify_delivery_signature,
)

# The shared signature vectors, checked by the Rust, Java, Go and (now) Python SDKs. The file lives
# in the platform repository; the test skips when this package is built on its own.
VECTORS = (
    Path(__file__).resolve().parents[3].parent
    / "rust-sdk"
    / "tests"
    / "fixtures"
    / "wire"
    / "webhook-signatures.json"
)

SECRET = "test-secret"
BODY = b'{"id":"0J0QNBQ5D4XKA","type":"a:b:c:d","attemptNumber":1}'
NOW = datetime(2026, 8, 7, 9, 32, 12, 500000, tzinfo=UTC)


def iso(t: datetime) -> str:
    return t.astimezone(UTC).strftime("%Y-%m-%dT%H:%M:%S.") + f"{t.microsecond // 1000:03d}Z"


def signed(ts: str, body: bytes = BODY, secret: str = SECRET) -> str:
    return compute_signature(secret, ts, body)


def code_of(**kwargs: object) -> str:
    with pytest.raises(WebhookSignatureError) as info:
        verify_delivery_signature(**kwargs)  # type: ignore[arg-type]
    return info.value.code


def test_env_var_name() -> None:
    assert SIGNING_SECRET_ENV_VAR == "FLOWCATALYST_SIGNING_SECRET"


def test_vectors_file_present_in_repository() -> None:
    if not VECTORS.exists():
        pytest.skip(f"shared vectors not present ({VECTORS}); split-repository build")
    assert json.loads(VECTORS.read_text("utf-8"))


def test_shared_signature_vectors() -> None:
    if not VECTORS.exists():
        pytest.skip(f"shared vectors not present ({VECTORS}); split-repository build")
    vectors = json.loads(VECTORS.read_text("utf-8"))
    assert vectors
    for vec in vectors:
        body = vec["body"].encode("utf-8")
        ts: str = vec["timestamp"]
        # The clock is pinned to the timestamp so the freshness window passes.
        at = datetime.fromtimestamp(int(ts), UTC) if ts.isdigit() else datetime.fromisoformat(ts)
        assert compute_signature(vec["secret"], ts, body) == vec["signature"], vec["name"]
        verify_delivery_signature(body, vec["signature"], ts, vec["secret"], now=at)
        assert check_delivery_signature(body, vec["signature"], ts, vec["secret"], now=at)
        assert not check_delivery_signature(
            b"x" + body, vec["signature"], ts, vec["secret"], now=at
        )
        assert (
            code_of(
                raw_body=b"x" + body,
                signature=vec["signature"],
                timestamp=ts,
                secret=vec["secret"],
                now=at,
            )
            == "invalid_signature"
        )


def test_valid_delivery_passes() -> None:
    ts = iso(NOW)
    verify_delivery_signature(BODY, signed(ts), ts, SECRET, now=NOW)
    assert check_delivery_signature(BODY, signed(ts), ts, SECRET, now=NOW)


def test_uppercase_hex_signature_is_accepted() -> None:
    ts = iso(NOW)
    verify_delivery_signature(BODY, signed(ts).upper(), ts, SECRET, now=NOW)


def test_unix_seconds_timestamp_is_accepted() -> None:
    ts = str(int(NOW.timestamp()))
    verify_delivery_signature(BODY, signed(ts), ts, SECRET, now=NOW)


@pytest.mark.parametrize("missing", [None, ""])
def test_missing_headers(missing: str | None) -> None:
    ts = iso(NOW)
    assert code_of(raw_body=BODY, signature=missing, timestamp=ts, secret=SECRET, now=NOW) == (
        "missing_signature"
    )
    assert code_of(
        raw_body=BODY, signature=signed(ts), timestamp=missing, secret=SECRET, now=NOW
    ) == ("missing_timestamp")


@pytest.mark.parametrize("secret", ["", None])
def test_empty_secret_fails_closed(secret: str | None) -> None:
    ts = iso(NOW)
    # Even a signature made with the empty key must not verify.
    sig = compute_signature("", ts, BODY)
    assert (
        code_of(raw_body=BODY, signature=sig, timestamp=ts, secret=secret, now=NOW)
        == "missing_secret"
    )
    assert not check_delivery_signature(BODY, sig, ts, secret or "", now=NOW)


@pytest.mark.parametrize("ts", ["not-a-time", "2026-08-07", "2026-08-07T09:32:12", "١٢٣٤", "12.5"])
def test_unparseable_timestamp(ts: str) -> None:
    assert (
        code_of(raw_body=BODY, signature=signed(ts), timestamp=ts, secret=SECRET, now=NOW)
        == "invalid_timestamp"
    )


def test_stale_timestamp_is_expired_at_the_tolerance_edge() -> None:
    fresh = iso(NOW - timedelta(seconds=300))
    verify_delivery_signature(BODY, signed(fresh), fresh, SECRET, now=NOW)  # exactly 300 s: ok
    stale = iso(NOW - timedelta(seconds=302))
    assert (
        code_of(raw_body=BODY, signature=signed(stale), timestamp=stale, secret=SECRET, now=NOW)
        == "timestamp_expired"
    )


def test_tolerance_is_configurable() -> None:
    ts = iso(NOW - timedelta(seconds=30))
    verify_delivery_signature(BODY, signed(ts), ts, SECRET, now=NOW)
    assert (
        code_of(
            raw_body=BODY,
            signature=signed(ts),
            timestamp=ts,
            secret=SECRET,
            now=NOW,
            tolerance_seconds=10,
        )
        == "timestamp_expired"
    )


def test_future_timestamp_beyond_grace_is_rejected() -> None:
    ok = iso(NOW + timedelta(seconds=60))
    verify_delivery_signature(BODY, signed(ok), ok, SECRET, now=NOW)  # 60 s ahead is the grace
    future = iso(NOW + timedelta(seconds=62))
    assert (
        code_of(raw_body=BODY, signature=signed(future), timestamp=future, secret=SECRET, now=NOW)
        == "timestamp_in_future"
    )


def test_wrong_secret() -> None:
    ts = iso(NOW)
    assert (
        code_of(
            raw_body=BODY,
            signature=signed(ts, secret="other"),
            timestamp=ts,
            secret=SECRET,
            now=NOW,
        )
        == "invalid_signature"
    )


def test_tampered_body() -> None:
    ts = iso(NOW)
    assert (
        code_of(raw_body=BODY + b" ", signature=signed(ts), timestamp=ts, secret=SECRET, now=NOW)
        == "invalid_signature"
    )


def test_signature_over_a_different_timestamp_string_is_rejected() -> None:
    ts = iso(NOW)
    other = iso(NOW + timedelta(seconds=1))
    assert (
        code_of(raw_body=BODY, signature=signed(other), timestamp=ts, secret=SECRET, now=NOW)
        == "invalid_signature"
    )


def test_non_hex_and_non_ascii_signature_is_a_plain_mismatch() -> None:
    ts = iso(NOW)
    for bad in ("zz", "é" * 64, signed(ts)[:-1]):
        assert (
            code_of(raw_body=BODY, signature=bad, timestamp=ts, secret=SECRET, now=NOW)
            == "invalid_signature"
        )


def test_naive_now_is_read_as_utc() -> None:
    ts = iso(NOW)
    verify_delivery_signature(BODY, signed(ts), ts, SECRET, now=NOW.replace(tzinfo=None))


def test_default_clock_is_used() -> None:
    ts = iso(datetime.now(UTC))
    verify_delivery_signature(BODY, signed(ts), ts, SECRET)


def test_bearer_gate() -> None:
    ts = iso(NOW)
    sig = signed(ts)
    verify_delivery_signature(
        BODY, sig, ts, SECRET, now=NOW, expected_bearer_token="tok", authorization="Bearer tok"
    )
    for auth, want in (
        (None, "missing_bearer"),
        ("Basic x", "missing_bearer"),
        ("Bearer no", "invalid_bearer"),
    ):
        assert (
            code_of(
                raw_body=BODY,
                signature=sig,
                timestamp=ts,
                secret=SECRET,
                now=NOW,
                expected_bearer_token="tok",
                authorization=auth,
            )
            == want
        )


def test_check_never_raises_for_bad_input() -> None:
    assert not check_delivery_signature(BODY, None, None, SECRET)
    assert not check_delivery_signature(BODY, "x", "y", SECRET)
    assert not check_delivery_signature(BODY, "x", iso(NOW), "")


def test_error_carries_code_and_message() -> None:
    err = WebhookSignatureError("invalid_signature", "Signature mismatch.")
    assert err.code == "invalid_signature"
    assert str(err) == "Signature mismatch."
    assert "invalid_signature" in repr(err)
