"""DataReader: exclusion always applied, fail closed, property-style test with seeded randomized cases"""

from __future__ import annotations

import json

import numpy as np
import pytest
from safetensors.numpy import save

from lethe_worker.datareader import (
    MAX_REQUEST_IDS,
    DataReader,
    ExclusionUnavailableError,
    build_exclusion,
    parse_id_list,
)
from lethe_worker.errors import InvalidResultError

DS = {"key": "datasets/d", "checksum": "0" * 64, "size_bytes": 1}


def _data(n: int = 40, with_ids: bool = True, id_base: int = 1000) -> bytes:
    r = np.random.default_rng(1)
    x = r.normal(size=(n, 3)).astype(np.float32)
    y = np.array([0, 1] * (n // 2), dtype=np.int64)
    t: dict[str, np.ndarray] = {"X": x, "y": y}
    if with_ids:
        t["ids"] = np.arange(id_base, id_base + n, dtype=np.int64)
    return save(t)


def _reader(files: dict[str, bytes]) -> DataReader:
    def read(key: str, checksum: str, max_bytes: int) -> bytes:  # noqa: ARG001
        return files[key]  # KeyError stands in for a missing object

    return DataReader(read)


def _excl(ids: list[int]) -> tuple[dict[str, bytes], dict[str, str]]:
    return {"models/e": build_exclusion(ids)}, {"key": "models/e", "checksum": "0" * 64}


def test_read_never_yields_tombstoned_rows_property() -> None:
    rng = np.random.default_rng(0)
    for _ in range(25):
        n_ex = int(rng.integers(0, 15))
        ex = sorted(int(v) for v in rng.choice(np.arange(1000, 1040), size=n_ex, replace=False))
        files, ref = _excl(ex)
        files["datasets/d"] = _data()
        rows = _reader(files).read(DS, ref if ex else None)
        kept_ids = set((rows.pos + 1000).tolist())
        assert kept_ids.isdisjoint(ex)
        assert len(rows.pos) == 40 - len(ex) and rows.n_original == 40


def test_missing_exclusion_fails_the_read() -> None:
    r = _reader({"datasets/d": _data()})
    with pytest.raises(Exception):  # noqa: B017 - KeyError from the missing object must not become an unfiltered read
        r.read(DS, {"key": "models/missing", "checksum": "0" * 64})


def test_missing_file_is_wrapped_as_exclusion_unavailable() -> None:
    def read(key: str, checksum: str, max_bytes: int) -> bytes:  # noqa: ARG001
        if key == "datasets/d":
            return _data()
        raise FileNotFoundError

    with pytest.raises(ExclusionUnavailableError):
        DataReader(read).read(DS, {"key": "models/e", "checksum": "0" * 64})


def test_malformed_or_noncanonical_exclusion_fails_closed() -> None:
    for bad in (b"not json", json.dumps({"ids": ["007"]}).encode(), json.dumps({"ids": [5]}).encode(), b"[]"):
        files = {"datasets/d": _data(), "models/e": bad}
        with pytest.raises(InvalidResultError):
            _reader(files).read(DS, {"key": "models/e", "checksum": "0" * 64})


def test_exclusion_without_row_identity_fails_closed() -> None:
    files, ref = _excl([1])
    files["datasets/d"] = _data(with_ids=False)
    with pytest.raises(ExclusionUnavailableError):
        _reader(files).read(DS, ref)


def test_classify_counts_and_cumulative_exclusion() -> None:
    files, ref = _excl([1001])
    files["datasets/d"] = _data()
    c = _reader(files).classify(DS, ref, ["1001", "1002", "1003", "999999", "007", "abc", "1002"])
    assert c.already_forgotten == 1
    assert c.forgotten == 2  # 1002 and 1003 (the duplicate counts once)
    assert c.unknown == 3  # 999999, 007 (non-canonical), abc
    assert c.superset_verified() and set(c.new_excluded) == {1001, 1002, 1003}
    assert json.loads(c.exclusion_json())["ids"] == ["1001", "1002", "1003"]
    assert c.forgotten_pos.tolist() == [2, 3]


def test_classify_on_dataset_without_ids_is_all_unknown() -> None:
    c = _reader({"datasets/d": _data(with_ids=False)}).classify(DS, None, ["1", "2"])
    assert (c.unknown, c.forgotten, c.already_forgotten) == (2, 0, 0)


def test_read_forgotten_returns_only_the_requested_rows() -> None:
    files = {"datasets/d": _data(), "repairs/i": json.dumps({"ids": ["1005", "1006", "nope"]}).encode()}
    rows = _reader(files).read_forgotten(DS, {"key": "repairs/i", "checksum": "0" * 64})
    assert rows.pos.tolist() == [5, 6]


def test_parse_id_list_bounds() -> None:
    assert parse_id_list(b'{"ids":["a"]}') == ["a"]
    for bad in (b'{"ids":"a"}', b'{"ids":[1]}', b"3"):
        with pytest.raises(InvalidResultError):
            parse_id_list(bad)
    too_many = json.dumps({"ids": [str(i) for i in range(MAX_REQUEST_IDS + 1)]}).encode()
    with pytest.raises(InvalidResultError):
        parse_id_list(too_many, MAX_REQUEST_IDS)
