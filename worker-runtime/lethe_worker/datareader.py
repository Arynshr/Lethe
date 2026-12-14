"""The single DataReader: every worker dataset read goes through here, the exclusion list is always
applied, and a missing or unverifiable exclusion list fails the read.

Row identity: datasets may carry an optional int64 `ids` tensor; a sample ID is its canonical decimal string.
"""

from __future__ import annotations

import json
import re
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from typing import Any, cast

import numpy as np

from lethe_worker.errors import InvalidResultError
from lethe_worker.parquet_data import load_parquet
from lethe_worker.serialization import bounded_load as load

MAX_ROWS = 1_000_000
MAX_COLS = 1024
MAX_DATASET_BYTES = 256 << 20
MAX_LIST_BYTES = 32 << 20
MAX_REQUEST_IDS = 10_000
MAX_EXCLUSION_IDS = MAX_ROWS
_CANON = re.compile(r"^(0|[1-9][0-9]{0,18})$")
_INT64_MAX = (1 << 63) - 1

ReadBytes = Callable[[str, str, int], bytes]  # (key, sha256, max_bytes) -> verified bytes (checksum BEFORE parse)


class ExclusionUnavailableError(InvalidResultError):
    """The exclusion list could not be loaded or verified: the job fails, nothing is read unfiltered."""

    def __init__(self) -> None:
        super().__init__("exclusion list unavailable")


@dataclass(frozen=True)
class Rows:
    """Kept rows only, with their positions in the ORIGINAL dataset (SISA shards are defined over original order)."""

    x: np.ndarray
    y: np.ndarray
    pos: np.ndarray
    n_original: int


@dataclass(frozen=True)
class Classification:
    """Counts + positions of the requested forget set; never the IDs themselves."""

    forgotten_pos: np.ndarray
    unknown: int
    already_forgotten: int
    forgotten: int
    old_excluded: tuple[int | str, ...]
    new_excluded: tuple[int | str, ...]

    def counts(self) -> dict[str, int]:
        return {"unknown": self.unknown, "already_forgotten": self.already_forgotten, "forgotten": self.forgotten}

    def exclusion_json(self) -> bytes:
        """Cumulative exclusion list (old ∪ new), canonical and sorted."""
        return build_exclusion(self.new_excluded)

    def superset_verified(self) -> bool:
        """Monotonic exclusion (SEC-DATA-03): child ⊇ parent."""
        return set(self.old_excluded) <= set(self.new_excluded)


def build_exclusion(ids: Sequence[int | str]) -> bytes:
    values = sorted({str(i) for i in ids})
    return json.dumps({"version": 1, "ids": values}, separators=(",", ":")).encode()


def parse_id_list(data: bytes, max_ids: int = MAX_EXCLUSION_IDS) -> list[str]:
    """Parse an id_list/exclusion artifact (JSON only). Entries are opaque strings; bounds enforced."""
    try:
        raw: object = json.loads(data)
    except ValueError as e:
        raise InvalidResultError("id list is not valid JSON") from e
    if not isinstance(raw, dict):
        raise InvalidResultError("id list malformed")
    ids: object = cast(dict[object, object], raw).get("ids")
    if not isinstance(ids, list):
        raise InvalidResultError("id list malformed")
    items = cast(list[object], ids)
    if len(items) > max_ids:
        raise InvalidResultError("id list malformed")
    out: list[str] = []
    for item in items:
        if not isinstance(item, str):
            raise InvalidResultError("id list malformed")
        out.append(item)
    return out


def _canonical(s: str) -> int | None:
    if _CANON.match(s):
        v = int(s)
        if v <= _INT64_MAX:
            return v
    return None


def _ref(m: Mapping[str, Any]) -> tuple[str, str]:
    return str(m["key"]), str(m["checksum"])


class DataReader:
    def __init__(self, read: ReadBytes) -> None:
        self._read = read

    # --- loading ---
    def _dataset(self, ds: Mapping[str, Any]) -> tuple[np.ndarray, np.ndarray, np.ndarray | None, np.ndarray]:
        key, checksum = _ref(ds)
        data = self._read(key, checksum, MAX_DATASET_BYTES)
        if data[:4] == b"PAR1":
            rows = load_parquet(data)
            return rows.x, rows.y, rows.ids, rows.split
        try:
            t = load(data)
        except Exception as e:  # noqa: BLE001 - parser errors are untrusted-input failures
            raise InvalidResultError("dataset is not valid safetensors") from e
        if set(t) not in ({"X", "y"}, {"X", "y", "ids"}):
            raise InvalidResultError("dataset needs tensors X, y and optionally ids")
        x, y, ids = t["X"], t["y"], t.get("ids")
        if (
            x.dtype != np.float32
            or (y.dtype != np.dtype(np.int64) and y.dtype != np.dtype(np.int32))
            or x.ndim != 2
            or y.ndim != 1
            or len(x) != len(y)
        ):
            raise InvalidResultError("dataset tensors have wrong dtype or shape")
        if not (2 <= len(x) <= MAX_ROWS) or not (1 <= x.shape[1] <= MAX_COLS) or not np.isfinite(x).all():
            raise InvalidResultError("dataset out of bounds")
        if ids is not None and (
            ids.dtype != np.int64 or ids.shape != (len(x),) or (ids < 0).any() or len(np.unique(ids)) != len(ids)
        ):
            raise InvalidResultError("dataset ids invalid")
        return x, y.astype(np.int64), ids, np.full(len(y), "train", dtype=object)

    def _exclusion(self, ref: Mapping[str, Any] | None) -> frozenset[int | str]:
        if ref is None:
            return frozenset()
        key, checksum = _ref(ref)
        try:
            ids = parse_id_list(self._read(key, checksum, MAX_LIST_BYTES))
        except FileNotFoundError as e:
            raise ExclusionUnavailableError from e
        out: list[int | str] = []
        for s in ids:
            v = _canonical(s)
            out.append(v if v is not None else s)
        return frozenset(out)

    # --- public reads ---
    def read(self, ds: Mapping[str, Any], exclusion: Mapping[str, Any] | None = None) -> Rows:
        """Kept rows only. Fails closed if the exclusion list cannot be loaded or cannot be applied."""
        x, y, ids, split = self._dataset(ds)
        excl = self._exclusion(exclusion)
        train = split == "train"
        if excl:
            if ids is None:
                raise ExclusionUnavailableError  # cannot honor tombstones without row identity
            if np.issubdtype(ids.dtype, np.integer) and any(not isinstance(value, int) for value in excl):
                raise ExclusionUnavailableError
            keep = train & ~np.isin(ids, np.asarray(list(excl), dtype=ids.dtype))
            pos = np.flatnonzero(keep).astype(np.int64)
        else:
            pos = np.flatnonzero(train).astype(np.int64)
        if len(pos) < 2 or len(np.unique(y[pos])) < 2:
            raise InvalidResultError("not enough retained rows or classes")
        return Rows(x[pos], y[pos], pos, len(x))

    def read_split(self, ds: Mapping[str, Any], split_name: str, exclusion: Mapping[str, Any] | None = None) -> Rows:
        """Evaluation-only split read. Strategies continue to receive `read_dataset`, which is train-only."""
        if split_name not in ("val", "test"):
            raise InvalidResultError("evaluation split is invalid")
        x, y, ids, split = self._dataset(ds)
        keep = split == split_name
        excluded = self._exclusion(exclusion)
        if excluded:
            if ids is None:
                raise ExclusionUnavailableError
            keep &= ~np.isin(ids.astype(str), np.asarray([str(v) for v in excluded], dtype=str))
        pos = np.flatnonzero(keep).astype(np.int64)
        if not len(pos):
            raise InvalidResultError("evaluation split is empty")
        return Rows(x[pos], y[pos], pos, len(x))

    def classify(
        self, ds: Mapping[str, Any], exclusion: Mapping[str, Any] | None, requested: Sequence[str]
    ) -> Classification:
        """Match requested IDs on the worker (the control plane never reads rows). Yields counts and positions only."""
        _, _, ids, split = self._dataset(ds)
        old = self._exclusion(exclusion)
        if ids is None:
            return Classification(
                np.empty(0, dtype=np.int64), len(requested), 0, 0, tuple(sorted(old)), tuple(sorted(old))
            )
        where = {str(v): i for i, v in enumerate(ids.tolist())}
        old_strings = {str(v) for v in old}
        new: set[str] = set()
        unknown = already = 0
        for r in requested:
            if r not in where:
                unknown += 1
            elif r in old_strings:
                already += 1
            else:
                new.add(r)
        pos = np.array(sorted(where[v] for v in new if split[where[v]] == "train"), dtype=np.int64)
        normalized_new: set[int | str] = set()
        for value in new:
            canonical = _canonical(value)
            normalized_new.add(value if canonical is None else canonical)
        return Classification(
            pos, unknown, already, len(new), tuple(sorted(old, key=str)), tuple(sorted(old | normalized_new, key=str))
        )

    def read_forgotten(self, ds: Mapping[str, Any], id_list: Mapping[str, Any]) -> Rows:
        """EVALUATION ONLY: the forgotten rows, to measure that influence was removed. Not exposed to plugins."""
        x, y, ids, split = self._dataset(ds)
        if ids is None:
            raise InvalidResultError("dataset has no ids")
        key, checksum = _ref(id_list)
        want = set(parse_id_list(self._read(key, checksum, MAX_LIST_BYTES), MAX_REQUEST_IDS))
        pos = np.flatnonzero(np.isin(ids.astype(str), np.asarray(sorted(want), dtype=str)) & (split == "train")).astype(
            np.int64
        )
        if len(pos) == 0:
            raise InvalidResultError("no forgotten rows found")
        return Rows(x[pos], y[pos], pos, len(x))
