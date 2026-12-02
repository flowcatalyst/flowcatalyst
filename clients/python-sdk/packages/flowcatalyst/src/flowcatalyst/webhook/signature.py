"""Verification for FlowCatalyst-signed deliveries.

Scheduled-job firings and dispatch webhooks both carry::

    X-FlowCatalyst-Signature: hex(HMAC-SHA256(timestamp + rawBody, secret))
    X-FlowCatalyst-Timestamp: 2026-08-07T09:32:12.123Z   (ms-precision ISO 8601)

signed with your application service account's signing secret. The byte format matches the
platform's router/dispatcher signers and the TypeScript, Java and Laravel verifiers: 5-minute
replay tolerance, 60-second future grace, constant-time compare.

The verifier is framework-agnostic: hand it the raw body and the two header values. The body MUST
be the raw bytes as received (sign-then-parse); a re-serialised JSON body will not verify.

The HMAC covers the timestamp header *string* exactly as sent; parsing the timestamp only feeds
the replay-window check. The platform emits millisecond ISO 8601 UTC; a bare Unix-seconds integer
is accepted for backward compatibility.
"""

from __future__ import annotations

import hashlib
import hmac
import math
from datetime import UTC, datetime
from typing import Final, Literal, get_args

__all__ = [
    "DEFAULT_TOLERANCE_SECONDS",
    "FUTURE_GRACE_SECONDS",
    "SIGNATURE_HEADER",
    "SIGNING_SECRET_ENV_VAR",
    "TIMESTAMP_HEADER",
    "WEBHOOK_SIGNATURE_ERROR_CODES",
    "WebhookSignatureError",
    "WebhookSignatureErrorCode",
    "check_delivery_signature",
    "compute_signature",
    "verify_delivery_signature",
]

SIGNATURE_HEADER: Final = "X-FlowCatalyst-Signature"
TIMESTAMP_HEADER: Final = "X-FlowCatalyst-Timestamp"

#: Environment variable the other SDKs read the signing secret from.
SIGNING_SECRET_ENV_VAR: Final = "FLOWCATALYST_SIGNING_SECRET"  # noqa: S105 (a name, not a secret)

#: Maximum age, in seconds, of a delivery before it is rejected as a replay.
DEFAULT_TOLERANCE_SECONDS: Final = 300

#: How far into the future, in seconds, a delivery timestamp may be (clock skew).
FUTURE_GRACE_SECONDS: Final = 60

WebhookSignatureErrorCode = Literal[
    "missing_secret",
    "missing_signature",
    "missing_timestamp",
    "invalid_timestamp",
    "timestamp_expired",
    "timestamp_in_future",
    "invalid_signature",
    "missing_bearer",
    "invalid_bearer",
]

#: Every code, for callers that want to map codes to responses exhaustively.
WEBHOOK_SIGNATURE_ERROR_CODES: Final = get_args(WebhookSignatureErrorCode)


class WebhookSignatureError(Exception):
    """Verification failure; ``code`` says exactly what to fix."""

    def __init__(self, code: WebhookSignatureErrorCode, message: str) -> None:
        super().__init__(message)
        self.code: WebhookSignatureErrorCode = code
        self.message = message

    def __repr__(self) -> str:
        return f"WebhookSignatureError(code={self.code!r}, message={self.message!r})"


def compute_signature(secret: str, timestamp: str, raw_body: bytes) -> str:
    """``hex(HMAC-SHA256(timestamp + raw_body, secret))``; exposed for tests and signers."""
    mac = hmac.new(secret.encode("utf-8"), digestmod=hashlib.sha256)
    mac.update(timestamp.encode("utf-8"))
    mac.update(raw_body)
    return mac.hexdigest()


def verify_delivery_signature(
    raw_body: bytes,
    signature: str | None,
    timestamp: str | None,
    secret: str,
    *,
    tolerance_seconds: int = DEFAULT_TOLERANCE_SECONDS,
    now: datetime | None = None,
    expected_bearer_token: str | None = None,
    authorization: str | None = None,
) -> None:
    """Verify a signed delivery; raise :class:`WebhookSignatureError` on any failure.

    Fail-closed: an empty ``secret`` is an error, not a bypass.

    Args:
        raw_body: The request body exactly as received.
        signature: Value of the ``X-FlowCatalyst-Signature`` header (hex; case-insensitive).
        timestamp: Value of the ``X-FlowCatalyst-Timestamp`` header.
        secret: Your application service account's signing secret.
        tolerance_seconds: Maximum age before a delivery is considered a replay.
        now: The clock, for tests; defaults to the current time. A naive value is read as UTC.
        expected_bearer_token: Optional second gate, AND-ed with the signature (never a
            substitute for it): when set, ``authorization`` must be exactly
            ``Bearer <expected_bearer_token>``.
        authorization: Value of the ``Authorization`` header (used with ``expected_bearer_token``).
    """
    if not secret:
        raise WebhookSignatureError("missing_secret", "Webhook signing secret is not configured.")
    if not signature:
        raise WebhookSignatureError("missing_signature", f"Missing {SIGNATURE_HEADER} header.")
    if not timestamp:
        raise WebhookSignatureError("missing_timestamp", f"Missing {TIMESTAMP_HEADER} header.")

    webhook_seconds = _parse_timestamp(timestamp)
    if webhook_seconds is None:
        raise WebhookSignatureError(
            "invalid_timestamp", f"Unparseable {TIMESTAMP_HEADER} '{timestamp}'."
        )
    now_seconds = math.floor(_utc(now if now is not None else datetime.now(UTC)).timestamp())
    if webhook_seconds < now_seconds - tolerance_seconds:
        raise WebhookSignatureError(
            "timestamp_expired",
            f"Delivery timestamp older than {tolerance_seconds}s - replay rejected.",
        )
    if webhook_seconds > now_seconds + FUTURE_GRACE_SECONDS:
        raise WebhookSignatureError(
            "timestamp_in_future", "Delivery timestamp is in the future - check clock sync."
        )

    expected = compute_signature(secret, timestamp, raw_body)
    if not hmac.compare_digest(expected.encode("utf-8"), signature.lower().encode("utf-8")):
        raise WebhookSignatureError("invalid_signature", "Signature mismatch.")

    # Layered bearer gate (opt-in). Runs AFTER the signature so the strong check is always
    # exercised; both must pass when configured.
    if expected_bearer_token:
        prefix = "Bearer "
        if not authorization or not authorization.startswith(prefix):
            raise WebhookSignatureError("missing_bearer", "Missing Authorization bearer token.")
        presented = authorization[len(prefix) :].encode("utf-8")
        if not hmac.compare_digest(presented, expected_bearer_token.encode("utf-8")):
            raise WebhookSignatureError("invalid_bearer", "Invalid bearer token.")


def check_delivery_signature(
    raw_body: bytes,
    signature: str | None,
    timestamp: str | None,
    secret: str,
    *,
    tolerance_seconds: int = DEFAULT_TOLERANCE_SECONDS,
    now: datetime | None = None,
    expected_bearer_token: str | None = None,
    authorization: str | None = None,
) -> bool:
    """:func:`verify_delivery_signature` as a boolean: ``False`` instead of raising.

    Use :func:`verify_delivery_signature` when you want to know *why* a delivery was refused.
    """
    try:
        verify_delivery_signature(
            raw_body,
            signature,
            timestamp,
            secret,
            tolerance_seconds=tolerance_seconds,
            now=now,
            expected_bearer_token=expected_bearer_token,
            authorization=authorization,
        )
    except WebhookSignatureError:
        return False
    return True


def _utc(value: datetime) -> datetime:
    return value.replace(tzinfo=UTC) if value.tzinfo is None else value


def _parse_timestamp(timestamp: str) -> int | None:
    """Unix seconds of a header value, or ``None`` when it is neither form the platform sends."""
    if timestamp.isascii() and timestamp.isdigit():
        return int(timestamp)
    try:
        parsed = datetime.fromisoformat(timestamp)
    except ValueError:
        return None
    if parsed.tzinfo is None:  # the platform always sends a zone; a bare local time is not one
        return None
    return math.floor(parsed.timestamp())
