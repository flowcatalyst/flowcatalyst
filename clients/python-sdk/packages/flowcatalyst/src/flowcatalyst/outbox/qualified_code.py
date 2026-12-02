"""Every code the platform facets on must be fully qualified."""

from __future__ import annotations

__all__ = ["assert_qualified_code"]


def assert_qualified_code(value: str, field: str) -> None:
    """Require ``application:subdomain:aggregate:action``: four non-empty colon-separated segments.

    The platform projects the first three segments out as application/subdomain/aggregate
    facets; a bare one-word code renders as ``name:::`` in the UI, facets under the wrong
    application, and denies the delivery pipeline the application linkage it uses to resolve
    signing credentials. The SDK therefore refuses to emit unqualified codes.

    Raises:
        ValueError: ``value`` is not a fully qualified code.
    """
    segments = value.split(":")
    if len(segments) != 4 or any(not s.strip() for s in segments):
        raise ValueError(
            f"{field} '{value}' must be a fully qualified code with four non-empty "
            "colon-separated segments: application:subdomain:aggregate:action "
            "(e.g. 'fulfil-go:fulfilment:part:create-pick')"
        )
