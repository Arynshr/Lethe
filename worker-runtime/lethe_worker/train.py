# pyright: reportUnknownMemberType=false, reportUnknownArgumentType=false, reportMissingTypeStubs=false, reportUnnecessaryContains=false
# (sklearn ships no stubs, hence the relaxed rules above)
"""Reference trainer (platform job `train`): safetensors in, safetensors out, bounded and finite-only."""

from __future__ import annotations

import numpy as np
from safetensors.numpy import load, save
from sklearn.linear_model import LogisticRegression

from lethe_worker.errors import InvalidResultError

MAX_ROWS = 1_000_000
MAX_COLS = 1024


def _dataset(data: bytes) -> tuple[np.ndarray, np.ndarray]:
    """Parse after the checksum was verified; reject anything outside the declared shape/dtype."""
    try:
        t = load(data)
    except Exception as e:  # noqa: BLE001 - parser errors are untrusted-input failures
        raise InvalidResultError("dataset is not valid safetensors") from e
    if set(t) != {"X", "y"}:
        raise InvalidResultError("dataset needs tensors X and y")
    x, y = t["X"], t["y"]
    if x.dtype != np.float32 or y.dtype not in (np.int64, np.int32) or x.ndim != 2 or y.ndim != 1 or len(x) != len(y):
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
    clf = LogisticRegression(max_iter=max_iter, random_state=seed)
    clf.fit(x, y)
    acc = float(clf.score(x, y))
    model = save(
        {
            "coef": np.ascontiguousarray(clf.coef_, dtype=np.float32),
            "intercept": np.ascontiguousarray(clf.intercept_, dtype=np.float32),
            "classes": np.ascontiguousarray(clf.classes_, dtype=np.int64),
        }
    )
    return model, {
        "train_accuracy": acc,
        "n_samples": float(len(x)),
        "n_features": float(x.shape[1]),
    }
