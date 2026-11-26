# pyright: reportUnknownMemberType=false

from __future__ import annotations

import io

import numpy as np
import pyarrow as pa
import pyarrow.parquet as pq
from hypothesis import given, settings
from hypothesis import strategies as st

from lethe_worker.datareader import DataReader, build_exclusion
from lethe_worker.parquet_data import validate


def dataset(n: int = 200, duplicate: bool = False) -> bytes:
    ids = [f"sample-{i}" for i in range(n)]
    if duplicate:
        ids[-1] = ids[0]
    split = ["train"] * 120 + ["val"] * 30 + ["test"] * (n - 150)
    table = pa.table(
        {
            "sample_id": ids,
            "split": split,
            "label": np.arange(n, dtype=np.int64) % 2,
            "feature_0": np.linspace(-1, 1, n, dtype=np.float32),
            "feature_1": np.linspace(1, -1, n, dtype=np.float64),
        }
    )
    out = io.BytesIO()
    pq.write_table(table, out)
    return out.getvalue()


def test_validation_is_aggregate_only_and_detects_duplicates() -> None:
    ok = validate(dataset())
    assert ok["validation.error_count"] == 0 and ok["validation.row_count"] == 200
    assert all("sample-" not in key for key in ok)
    bad = validate(dataset(duplicate=True))
    assert bad["validation.error.duplicate_sample_id"] == 1


def test_validation_rejects_reintroduced_tombstone() -> None:
    result = validate(dataset(), frozenset({"sample-5"}))
    assert result["validation.error.forgotten_id_reintroduced"] == 1


@given(st.sets(st.integers(min_value=0, max_value=119), max_size=80))
@settings(max_examples=30, deadline=None)
def test_datareader_never_yields_tombstoned_parquet_rows(excluded: set[int]) -> None:
    raw = dataset()
    files = {
        "datasets/d": raw,
        "models/e": build_exclusion([f"sample-{i}" for i in excluded]),
    }
    reader = DataReader(lambda key, _checksum, _maximum: files[key])
    rows = reader.read(
        {"key": "datasets/d", "checksum": "0" * 64, "size_bytes": len(raw)},
        {"key": "models/e", "checksum": "0" * 64},
    )
    assert set(rows.pos.tolist()).isdisjoint(excluded)
    assert all(position < 120 for position in rows.pos)
