"""Gaussian naive Bayes from additive sufficient statistics (count, sum, sum of squares per class).

Because the model *is* its sufficient statistics, removing rows is an exact subtraction: `decrement` equals retraining
on the remaining rows up to float64 rounding (not bit-identity). No autograd, no data-derived execution.
"""

from __future__ import annotations

import numpy as np

from lethe_worker.errors import InvalidResultError

DEFAULT_SMOOTHING = 1e-9
KEYS = frozenset({"nb_count", "nb_sum", "nb_sumsq", "nb_smoothing", "classes"})


def fit(x: np.ndarray, y: np.ndarray, classes: int, smoothing: float = DEFAULT_SMOOTHING) -> dict[str, np.ndarray]:
    if not 0.0 < smoothing <= 1.0:
        raise InvalidResultError("naive Bayes smoothing is out of range")
    count = np.bincount(y, minlength=classes).astype(np.float64)
    total = np.zeros((classes, x.shape[1]), dtype=np.float64)
    squares = np.zeros_like(total)
    np.add.at(total, y, x)
    np.add.at(squares, y, x * x)
    return {
        "nb_count": count,
        "nb_sum": total,
        "nb_sumsq": squares,
        "nb_smoothing": np.array([smoothing], dtype=np.float64),
    }


def decrement(tensors: dict[str, np.ndarray], x: np.ndarray, y: np.ndarray) -> dict[str, np.ndarray]:
    """Exactly remove rows; refuses to empty a class (the model would no longer define that class)."""
    if len(x) == 0 or x.ndim != 2 or len(x) != len(y) or x.shape[1] != tensors["nb_sum"].shape[1]:
        raise InvalidResultError("forget rows are invalid")
    classes = tensors["nb_count"].shape[0]
    if int(y.min()) < 0 or int(y.max()) >= classes:
        raise InvalidResultError("forget labels are outside the model's classes")
    removed = fit(x, y, classes, float(tensors["nb_smoothing"][0]))
    count = tensors["nb_count"] - removed["nb_count"]
    if (count < 1.0).any():
        raise InvalidResultError("removal would empty a class")
    return {
        **tensors,
        "nb_count": count,
        "nb_sum": tensors["nb_sum"] - removed["nb_sum"],
        "nb_sumsq": tensors["nb_sumsq"] - removed["nb_sumsq"],
    }


def probabilities(tensors: dict[str, np.ndarray], x: np.ndarray) -> np.ndarray:
    count, total, squares = tensors["nb_count"], tensors["nb_sum"], tensors["nb_sumsq"]
    if x.shape[1] != total.shape[1] or not (count >= 1.0).all():
        raise InvalidResultError("model/dataset mismatch")
    n = count.sum()
    mean = total / count[:, None]
    variance = np.maximum(squares / count[:, None] - mean * mean, 0.0)
    overall = total.sum(axis=0) / n
    overall_var = np.maximum(squares.sum(axis=0) / n - overall * overall, 0.0)
    variance = variance + float(tensors["nb_smoothing"][0]) * max(float(overall_var.max()), 1e-12)
    log_like = -0.5 * (
        np.log(2.0 * np.pi * variance).sum(axis=1)[None, :]
        + (((x[:, None, :] - mean[None, :, :]) ** 2) / variance[None, :, :]).sum(axis=2)
    )
    scores = log_like + np.log(count / n)[None, :]
    shifted = scores - scores.max(axis=1, keepdims=True)
    exp = np.exp(np.clip(shifted, -700.0, 0.0))
    return exp / exp.sum(axis=1, keepdims=True)
