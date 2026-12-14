"""Gaussian naive Bayes sufficient statistics: exact row removal by subtraction (ADR-0013).

Self-contained on purpose (plugins depend on `ctx` only). The layout mirrors the worker's gaussian_nb template; a parity
test in this package's tests compares both implementations against retraining.
"""

from __future__ import annotations

import numpy as np
from lethe_unlearning_numpy.serialization import canonical_save
from lethe_unlearning_numpy.serialization import bounded_load as load

KEYS = frozenset({"nb_count", "nb_sum", "nb_sumsq", "nb_smoothing", "classes"})
MAX_PARAMETERS = 5200


def parse(data: bytes) -> dict[str, np.ndarray]:
    """Checksum is verified by ctx before this runs; here the layout and shapes are validated before use."""
    tensors = {name: np.asarray(value) for name, value in load(data).items()}
    if frozenset(tensors) != KEYS:
        raise ValueError("model is not a gaussian_nb model")
    count, total, squares, classes = tensors["nb_count"], tensors["nb_sum"], tensors["nb_sumsq"], tensors["classes"]
    if count.ndim != 1 or total.ndim != 2 or total.shape != squares.shape or total.shape[0] != count.shape[0]:
        raise ValueError("model tensors are inconsistent")
    if not 2 <= count.size <= 20 or not 1 <= total.shape[1] <= 128:
        raise ValueError("model dimensions are out of range")
    if classes.shape != count.shape or classes.dtype != np.int64 or not np.array_equal(classes, np.arange(count.size)):
        raise ValueError("model classes are invalid")
    if count.size + total.size + squares.size + classes.size + tensors["nb_smoothing"].size > MAX_PARAMETERS:
        raise ValueError("model exceeds the parameter bound")
    if any(t.dtype != np.float64 for t in (count, total, squares, tensors["nb_smoothing"])):
        raise ValueError("model statistics must be float64")
    smoothing = tensors["nb_smoothing"]
    if smoothing.shape != (1,) or not np.isfinite(smoothing[0]) or not 0.0 < smoothing[0] <= 1.0:
        raise ValueError("model smoothing is invalid")
    if not all(np.isfinite(t).all() for t in (count, total, squares)) or not np.all(count >= 1.0):
        raise ValueError("model contains non-finite or invalid statistics")
    if not np.all(count == np.floor(count)) or not np.all(squares >= 0.0):
        raise ValueError("model contains invalid statistics")
    return {k: (v if k == "classes" else v.astype(np.float64)) for k, v in tensors.items()}


def encode(tensors: dict[str, np.ndarray]) -> bytes:
    return canonical_save(
        {k: np.ascontiguousarray(v) for k, v in tensors.items()},
        metadata={"template": "gaussian_nb", "version": "1"},
    )


def decrement(tensors: dict[str, np.ndarray], x: np.ndarray, y: np.ndarray) -> dict[str, np.ndarray]:
    """Subtract the rows' per-class statistics. Refuses to empty a class (the model would no longer define it)."""
    classes = tensors["nb_count"].shape[0]
    if x.ndim != 2 or len(x) == 0 or len(x) != len(y) or x.shape[1] != tensors["nb_sum"].shape[1]:
        raise ValueError("forget rows do not match the model")
    labels = np.asarray(y, dtype=np.int64)
    # labels are positions into `classes`: the trainer encodes them as indices; reject anything else
    if int(labels.min()) < 0 or int(labels.max()) >= classes:
        raise ValueError("forget labels are outside the model's classes")
    values = x.astype(np.float64)
    count = np.bincount(labels, minlength=classes).astype(np.float64)
    total = np.zeros((classes, values.shape[1]), dtype=np.float64)
    squares = np.zeros_like(total)
    np.add.at(total, labels, values)
    np.add.at(squares, labels, values * values)
    remaining = tensors["nb_count"] - count
    if (remaining < 1.0).any():
        raise ValueError("removal would empty a class")
    return {
        **tensors,
        "nb_count": remaining,
        "nb_sum": tensors["nb_sum"] - total,
        "nb_sumsq": tensors["nb_sumsq"] - squares,
    }


def probabilities(tensors: dict[str, np.ndarray], x: np.ndarray) -> np.ndarray:
    count, total, squares = tensors["nb_count"], tensors["nb_sum"], tensors["nb_sumsq"]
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


def loss(tensors: dict[str, np.ndarray], x: np.ndarray, y: np.ndarray) -> float:
    prob = probabilities(tensors, x.astype(np.float64))
    return float(-np.mean(np.log(np.clip(prob[np.arange(len(y)), np.asarray(y, dtype=np.int64)], 1e-12, 1.0))))
