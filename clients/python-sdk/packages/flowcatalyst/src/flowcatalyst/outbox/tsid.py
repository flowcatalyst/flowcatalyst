"""Time-sorted ids: 13-character Crockford Base32 strings.

Port of the Go SDK's ``tsid`` package (the platform's own generator forwards to it), so ids from
every SDK share one layout::

    bits 63..22  timestamp (42 bits, milliseconds since the Unix epoch)
    bits 21..10  sequence  (12 bits)
    bits  9..0   random    (10 bits)

The sequence outranks the random field, so ids minted inside one millisecond sort in the order they
were minted (sorting is by string; Crockford Base32 preserves bit order). Inside one process the
result is strictly increasing: a repeated millisecond increments the sequence, an exhausted
sequence (4096 ids in one millisecond) borrows the next millisecond rather than wrapping (a
free-running counter wrapped, and collided whenever the random bits matched too), and the state
only moves forward, so a wall-clock step backwards cannot reuse a value.
"""

from __future__ import annotations

import secrets
import threading
import time
from collections.abc import Callable

__all__ = ["TsidGenerator", "generate", "generate_with_prefix", "is_valid"]

_ALPHABET = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
_LENGTH = 13


class TsidGenerator:
    """A TSID source with its own state. The module-level :func:`generate` uses one shared instance.

    Args:
        now_ms: The clock, Unix milliseconds; for tests.
    """

    def __init__(self, now_ms: Callable[[], int] | None = None) -> None:
        self._now_ms = now_ms or (lambda: time.time_ns() // 1_000_000)
        self._lock = threading.Lock()
        self._last_ms = 0
        self._last_seq = 0

    def _next_ms_seq(self) -> tuple[int, int]:
        with self._lock:
            now = self._now_ms()
            if now > self._last_ms:
                self._last_ms, self._last_seq = now, secrets.randbits(12)
            elif self._last_seq < 0xFFF:
                self._last_seq += 1
            else:
                self._last_ms, self._last_seq = self._last_ms + 1, secrets.randbits(12)
            return self._last_ms, self._last_seq

    def generate(self) -> str:
        """A new 13-character TSID; strictly increasing within this generator."""
        ms, seq = self._next_ms_seq()
        value = ((ms & 0x3FFFFFFFFFF) << 22) | ((seq & 0xFFF) << 10) | secrets.randbits(10)
        return _encode(value)


def _encode(value: int) -> str:
    chars = ["0"] * _LENGTH
    for i in range(_LENGTH - 1, -1, -1):
        chars[i] = _ALPHABET[value & 0x1F]
        value >>= 5
    return "".join(chars)


_shared = TsidGenerator()


def generate() -> str:
    """A new 13-character TSID; strictly increasing within the process."""
    return _shared.generate()


def generate_with_prefix(prefix: str) -> str:
    """A typed TSID, ``{prefix}_{13 characters}`` (for your own entities)."""
    if not prefix or "_" in prefix:
        raise ValueError("TSID prefix must be non-empty and contain no underscore.")
    return f"{prefix}_{generate()}"


def is_valid(tsid: str) -> bool:
    """Whether ``tsid`` is 13 Crockford Base32 characters."""
    return len(tsid) == _LENGTH and all(c in _ALPHABET for c in tsid.upper())
