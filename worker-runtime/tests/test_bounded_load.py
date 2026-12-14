"""SEC-ART-02: artifacts are parsed with explicit limits, and no read site bypasses them."""

from __future__ import annotations

import json
import re
import struct
from pathlib import Path

import numpy as np
import pytest

from lethe_worker.serialization import MAX_HEADER_BYTES, MAX_RANK, MAX_TENSORS, bounded_load, canonical_save


def raw(header: dict[str, object], data: bytes = b"") -> bytes:
    h = json.dumps(header, separators=(",", ":")).encode()
    h += b" " * (-len(h) % 8)
    return struct.pack("<Q", len(h)) + h + data


def test_round_trips_everything_the_writer_emits() -> None:
    t = {
        "a": np.arange(6, dtype=np.float32).reshape(2, 3),
        "b": np.arange(3, dtype=np.int64),
        "c": np.zeros(2, dtype=np.uint8),
        "d": np.ones((2, 2, 2), dtype=np.float64),
        "e": np.zeros(2, dtype=np.int32),
    }
    out = bounded_load(canonical_save(t, {"k": "v"}))
    assert set(out) == set(t) and all(np.array_equal(out[k], t[k]) for k in t)


def test_rejects_too_many_tensors() -> None:
    n = MAX_TENSORS + 1
    blob = raw({f"t{i}": {"dtype": "U8", "shape": [1], "data_offsets": [i, i + 1]} for i in range(n)}, b"\0" * n)
    with pytest.raises(ValueError, match="too many tensors"):
        bounded_load(blob)
    ok = MAX_TENSORS
    bounded_load(
        raw({f"t{i}": {"dtype": "U8", "shape": [1], "data_offsets": [i, i + 1]} for i in range(ok)}, b"\0" * ok)
    )


@pytest.mark.parametrize("dtype,size", [("F16", 2), ("BF16", 2), ("BOOL", 1), ("U16", 2), ("F8_E4M3", 1)])
def test_rejects_dtypes_outside_the_writer_allowlist(dtype: str, size: int) -> None:
    with pytest.raises(ValueError, match="dtype"):
        bounded_load(raw({"t": {"dtype": dtype, "shape": [2], "data_offsets": [0, 2 * size]}}, b"\0" * 2 * size))


def test_rejects_excess_rank_and_bad_dims() -> None:
    shape = [1] * (MAX_RANK + 1)
    with pytest.raises(ValueError, match="shape"):
        bounded_load(raw({"t": {"dtype": "U8", "shape": shape, "data_offsets": [0, 1]}}, b"\0"))
    for bad in ([-1], [True], ["2"], [1.5], "2"):
        with pytest.raises(ValueError, match="shape"):
            bounded_load(raw({"t": {"dtype": "U8", "shape": bad, "data_offsets": [0, 1]}}, b"\0"))


@pytest.mark.parametrize(
    "blob",
    [
        b"",
        b"\x01\x02",
        struct.pack("<Q", 10**12) + b"{}",
        struct.pack("<Q", MAX_HEADER_BYTES + 1) + b"{}",
        struct.pack("<Q", 2) + b"[]",
        struct.pack("<Q", 4) + b"nope",
        raw({"t": 5}),
        raw({"t": {"shape": [1], "data_offsets": [0, 1]}}),
    ],
)
def test_rejects_malformed_headers(blob: bytes) -> None:
    with pytest.raises(ValueError):
        bounded_load(blob)


def test_the_reference_parser_still_guards_structure() -> None:
    # declared shape far larger than the data; the bounds check passes it on and the reference loader rejects it
    with pytest.raises(Exception):  # noqa: B017  # (safetensors raises its own error type)
        bounded_load(raw({"t": {"dtype": "F64", "shape": [1000000, 1000000], "data_offsets": [0, 8]}}, b"\0" * 8))


def test_no_read_site_uses_the_unbounded_loader() -> None:
    root = Path(__file__).resolve().parents[2]
    offenders: list[str] = []
    for base in (root / "worker-runtime" / "lethe_worker", root / "plugins"):
        for path in base.rglob("*.py"):
            if "tests" in path.parts or ".venv" in path.parts or path.name == "serialization.py":
                continue
            if re.search(r"from safetensors(\.numpy)? import (.*\b)?load\b", path.read_text(encoding="utf-8")):
                offenders.append(str(path.relative_to(root)))
    assert offenders == [], f"use bounded_load, not safetensors load: {offenders}"
