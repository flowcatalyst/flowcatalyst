from __future__ import annotations

import re
import threading

import pytest

from flowcatalyst.outbox import tsid

PATTERN = re.compile(r"^[0-9A-HJKMNP-TV-Z]{13}$")


def test_shape() -> None:
    value = tsid.generate()
    assert PATTERN.match(value)
    assert tsid.is_valid(value)
    assert tsid.is_valid(value.lower())
    assert not tsid.is_valid("short")
    assert not tsid.is_valid("0" * 12 + "U")  # U is not in the Crockford alphabet


def test_strictly_increasing_in_a_tight_loop() -> None:
    ids = [tsid.generate() for _ in range(20000)]
    assert ids == sorted(ids)
    assert len(set(ids)) == len(ids)


def test_same_millisecond_ids_are_ordered_and_unique() -> None:
    gen = tsid.TsidGenerator(lambda: 1_900_000_000_000)
    ids = [gen.generate() for _ in range(10000)]  # more than the 4096 sequence values
    assert len(set(ids)) == len(ids)
    assert ids == sorted(ids)


def test_exhausted_sequence_borrows_the_next_millisecond_instead_of_wrapping() -> None:
    gen = tsid.TsidGenerator(lambda: 2_000_000_000_000)
    ids = [gen.generate() for _ in range(4097 * 3)]
    # The Go counter-wrap bug: a free-running 12-bit counter repeated (ms, seq) after 4096 ids and
    # collided whenever the 10 random bits matched as well. Here (ms, seq) never repeats.
    pairs = {(tsid_ms_seq(i)) for i in ids}
    assert len(pairs) == len(ids)
    assert ids == sorted(ids)


def test_clock_stepping_backwards_never_reuses_a_value() -> None:
    now = [2_100_000_000_000]
    gen = tsid.TsidGenerator(lambda: now[0])
    first = [gen.generate() for _ in range(5)]
    now[0] -= 5000
    second = [gen.generate() for _ in range(5)]
    assert first + second == sorted(first + second)
    assert len(set(first + second)) == 10


def test_unique_across_threads() -> None:
    out: list[list[str]] = []

    def work() -> None:
        out.append([tsid.generate() for _ in range(2000)])

    threads = [threading.Thread(target=work) for _ in range(8)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    flat = [i for chunk in out for i in chunk]
    assert len(set(flat)) == len(flat) == 16000
    for chunk in out:
        assert chunk == sorted(chunk)


def test_timestamp_is_unix_epoch_milliseconds() -> None:
    import time

    value = tsid.generate()
    ms = tsid_decode(value) >> 22
    assert abs(ms - time.time() * 1000) < 5000


def test_prefixed() -> None:
    assert re.match(r"^cmt_[0-9A-HJKMNP-TV-Z]{13}$", tsid.generate_with_prefix("cmt"))
    for bad in ("", "a_b"):
        with pytest.raises(ValueError, match="prefix"):
            tsid.generate_with_prefix(bad)


def tsid_decode(value: str) -> int:
    alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
    n = 0
    for c in value:
        n = (n << 5) | alphabet.index(c)
    return n


def tsid_ms_seq(value: str) -> tuple[int, int]:
    n = tsid_decode(value)
    return n >> 22, (n >> 10) & 0xFFF
