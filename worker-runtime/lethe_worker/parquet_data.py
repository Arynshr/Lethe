"""Bounded Parquet dataset parsing and aggregate-only validation (R-DATA)."""
# pyright: reportUnknownMemberType=false, reportUnknownArgumentType=false

from __future__ import annotations

import io
from dataclasses import dataclass

import numpy as np
import pyarrow as pa
import pyarrow.parquet as pq

from lethe_worker.errors import InvalidResultError

MAX_ROWS = 100_000
MAX_FEATURES = 128
MAX_CLASSES = 20
MAX_ID_BYTES = 256


@dataclass(frozen=True)
class ParquetRows:
    x: np.ndarray
    y: np.ndarray
    ids: np.ndarray
    split: np.ndarray


def _bad_id(value: str) -> bool:
    return not value or len(value.encode("utf-8")) > MAX_ID_BYTES or any(ord(ch) < 32 or ord(ch) == 127 for ch in value)


def load_parquet(data: bytes) -> ParquetRows:
    """Parse a flat primitive table in bounded batches after its checksum has been verified."""
    try:
        parquet = pq.ParquetFile(io.BytesIO(data))
    except (OSError, ValueError, pa.ArrowException) as exc:
        raise InvalidResultError("dataset is not valid Parquet") from exc
    if parquet.metadata.num_rows > MAX_ROWS:
        raise InvalidResultError("dataset row cap exceeded")
    names = parquet.schema_arrow.names
    reserved = {"sample_id", "split", "label"}
    if not reserved <= set(names):
        raise InvalidResultError("dataset reserved columns are missing")
    features = [name for name in names if name not in reserved]
    if not (1 <= len(features) <= MAX_FEATURES):
        raise InvalidResultError("dataset feature cap exceeded")
    schema = parquet.schema_arrow
    if not pa.types.is_string(schema.field("sample_id").type) or not pa.types.is_string(schema.field("split").type):
        raise InvalidResultError("dataset identity columns have unsupported types")
    if not pa.types.is_integer(schema.field("label").type):
        raise InvalidResultError("dataset label has unsupported type")
    if any(not pa.types.is_floating(schema.field(name).type) for name in features):
        raise InvalidResultError("dataset features have unsupported types")
    ids: list[str] = []
    splits: list[str] = []
    labels: list[int] = []
    chunks: list[np.ndarray] = []
    for batch in parquet.iter_batches(batch_size=4096, columns=["sample_id", "split", "label", *features]):
        values = batch.to_pydict()
        batch_ids = values["sample_id"]
        batch_splits = values["split"]
        batch_labels = values["label"]
        if any(v is None for v in batch_ids + batch_splits + batch_labels):
            raise InvalidResultError("dataset reserved values are missing")
        ids.extend(str(v) for v in batch_ids)
        splits.extend(str(v) for v in batch_splits)
        labels.extend(int(v) for v in batch_labels)
        cols: list[np.ndarray] = []
        for name in features:
            if any(v is None for v in values[name]):
                raise InvalidResultError("dataset feature values are missing")
            cols.append(np.asarray(values[name], dtype=np.float64))
        chunks.append(np.column_stack(cols))
    if not ids:
        raise InvalidResultError("dataset is empty")
    x = np.vstack(chunks)
    return ParquetRows(
        np.ascontiguousarray(x, dtype=np.float32),
        np.asarray(labels, dtype=np.int64),
        np.asarray(ids, dtype=object),
        np.asarray(splits, dtype=object),
    )


def validate(data: bytes, excluded: frozenset[str] = frozenset()) -> dict[str, float]:
    """Return aggregate counts only. Any nonzero `validation.error_count` makes the version invalid server-side."""
    errors: dict[str, int] = {}

    def add(code: str, count: int = 1) -> None:
        errors[code] = errors.get(code, 0) + count

    try:
        rows = load_parquet(data)
    except InvalidResultError:
        return {
            "validation.row_count": 0.0,
            "validation.train_rows": 0.0,
            "validation.val_rows": 0.0,
            "validation.test_rows": 0.0,
            "validation.feature_count": 0.0,
            "validation.class_count": 0.0,
            "validation.missing_value_count": 0.0,
            "validation.error_count": 1.0,
            "validation.error.invalid_parquet": 1.0,
        }
    if any(_bad_id(str(v)) for v in rows.ids):
        add("invalid_sample_id")
    unique, counts = np.unique(rows.ids, return_counts=True)
    duplicate_count = int(np.sum(counts[counts > 1] - 1))
    if duplicate_count:
        add("duplicate_sample_id", duplicate_count)
    allowed = np.isin(rows.split, np.asarray(["train", "val", "test"], dtype=object))
    if not bool(allowed.all()):
        add("invalid_split", int(np.count_nonzero(~allowed)))
    if not np.isfinite(rows.x).all():
        add("non_finite_feature", int(np.size(rows.x) - np.count_nonzero(np.isfinite(rows.x))))
    train = rows.split == "train"
    train_classes = np.unique(rows.y[train])
    class_count = len(train_classes)
    if class_count < 2 or class_count > MAX_CLASSES or not np.array_equal(train_classes, np.arange(class_count)):
        add("invalid_label")
    if np.any(rows.y < 0) or (class_count and np.any(rows.y >= class_count)):
        add("invalid_label")
    split_counts = {name: int(np.count_nonzero(rows.split == name)) for name in ("train", "val", "test")}
    if split_counts["train"] < 100:
        add("train_too_small")
    if split_counts["test"] < 50:
        add("test_too_small")
    reintroduced = int(sum(str(value) in excluded for value in unique))
    if reintroduced:
        add("forgotten_id_reintroduced", reintroduced)
    result: dict[str, float] = {
        "validation.row_count": float(len(rows.y)),
        "validation.train_rows": float(split_counts["train"]),
        "validation.val_rows": float(split_counts["val"]),
        "validation.test_rows": float(split_counts["test"]),
        "validation.feature_count": float(rows.x.shape[1]),
        "validation.class_count": float(class_count),
        "validation.missing_value_count": 0.0,
        "validation.error_count": float(sum(errors.values())),
    }
    result.update({f"validation.error.{code}": float(count) for code, count in errors.items()})
    return result
