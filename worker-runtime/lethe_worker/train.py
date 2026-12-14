"""Compatibility wrapper for the installed `logreg_softmax@1` numpy trainer."""

from __future__ import annotations

import numpy as np

from lethe_worker.errors import InvalidResultError
from lethe_worker.serialization import bounded_load as load
from lethe_worker.templates import Params
from lethe_worker.templates import train as train_template

MAX_ROWS = 100_000
MAX_COLS = 128


def _dataset(data: bytes) -> tuple[np.ndarray, np.ndarray]:
    """Parse after the checksum was verified; reject anything outside the declared shape/dtype."""
    try:
        t = load(data)
    except Exception as e:  # noqa: BLE001 - parser errors are untrusted-input failures
        raise InvalidResultError("dataset is not valid safetensors") from e
    if set(t) != {"X", "y"}:
        raise InvalidResultError("dataset needs tensors X and y")
    x, y = t["X"], t["y"]
    if (
        x.dtype != np.dtype(np.float32)
        or y.dtype not in (np.dtype(np.int64), np.dtype(np.int32))
        or x.ndim != 2
        or y.ndim != 1
        or len(x) != len(y)
    ):
        raise InvalidResultError("dataset tensors have wrong dtype or shape")
    if not (2 <= len(x) <= MAX_ROWS) or not (1 <= x.shape[1] <= MAX_COLS) or not np.isfinite(x).all():
        raise InvalidResultError("dataset out of bounds")
    if len(np.unique(y)) < 2:
        raise InvalidResultError("dataset needs at least two classes")
    return x, y.astype(np.int64)


def train(data: bytes, *, seed: int, max_iter: int) -> tuple[bytes, dict[str, float]]:
    """Fit a softmax/logistic model and return (model.safetensors bytes, metrics)."""
    x, y = _dataset(data)
    return fit(x, y, seed=seed, max_iter=max_iter)


def fit(x: np.ndarray, y: np.ndarray, *, seed: int, max_iter: int) -> tuple[bytes, dict[str, float]]:
    """Fit on rows already produced by the DataReader (exclusion applied)."""
    return train_template(
        "logreg_softmax",
        x,
        y,
        Params(
            epochs=min(max_iter, 50),
            batch_size=min(128, len(x)),
            learning_rate=0.1,
            seed=seed,
        ),
    )
