"""Seeded numpy-only aggregate metrics and percentile bootstrap intervals."""

from __future__ import annotations

import math
from collections.abc import Callable

import numpy as np

# ROC-AUC sorts per class per bootstrap replicate; bound the work and report it unavailable beyond the cap.
MAX_AUC_CELLS = 2_000_000
MIN_FINITE_FRACTION = 0.9


def percentile_interval(
    values: np.ndarray,
    statistic: Callable[[np.ndarray], float],
    *,
    seed: int,
    samples: int,
    confidence: float,
) -> tuple[float, float, float, int]:
    """Percentile bootstrap. Undefined replicates (NaN) are dropped; too many undefined ones reject the metric."""
    if not (1 <= samples <= 2000 and 0 < confidence < 1) or not len(values):
        raise ValueError("bootstrap configuration is invalid")
    point = float(statistic(values))
    if not np.isfinite(point):
        raise ValueError("statistic is undefined on this sample")
    rng = np.random.default_rng(seed)
    estimates = np.empty(samples, dtype=np.float64)
    for index in range(samples):
        estimates[index] = statistic(values[rng.integers(0, len(values), len(values))])
    finite = estimates[np.isfinite(estimates)]
    if len(finite) < MIN_FINITE_FRACTION * samples:
        raise ValueError("statistic is undefined on too many bootstrap replicates")
    alpha = (1.0 - confidence) / 2.0
    low, high = np.quantile(finite, [alpha, 1.0 - alpha])
    return point, float(low), float(high), len(values)


def classification_values(probabilities: np.ndarray, labels: np.ndarray) -> dict[str, np.ndarray]:
    """Per-sample values whose mean is the metric (only metrics that are plain means belong here)."""
    predicted = np.argmax(probabilities, axis=1)
    loss = -np.log(np.clip(probabilities[np.arange(len(labels)), labels], 1e-12, 1.0))
    return {"accuracy": (predicted == labels).astype(np.float64), "log_loss": loss}


def _average_ranks(score: np.ndarray) -> np.ndarray:
    order = np.argsort(score, kind="mergesort")
    ordered = score[order]
    new_group = np.r_[True, ordered[1:] != ordered[:-1]]
    starts = np.flatnonzero(new_group)
    ends = np.r_[starts[1:], len(score)]
    ranks = np.empty(len(score), dtype=np.float64)
    ranks[order] = ((starts + ends + 1) / 2.0)[np.cumsum(new_group) - 1]
    return ranks


def auc_binary(score: np.ndarray, positive: np.ndarray) -> float:
    """Mann-Whitney ROC-AUC with tie-averaged ranks; NaN when either class is absent."""
    n_pos = int(np.count_nonzero(positive))
    n_neg = len(positive) - n_pos
    if n_pos == 0 or n_neg == 0:
        return float("nan")
    ranks = _average_ranks(score)
    return float((ranks[positive].sum() - n_pos * (n_pos + 1) / 2.0) / (n_pos * n_neg))


def classification_statistics(
    probabilities: np.ndarray, labels: np.ndarray
) -> dict[str, Callable[[np.ndarray], float]]:
    """Statistics over *index* arrays, so class-level metrics are bootstrapped exactly (not as constants).

    Macro metrics average over classes present in the (re)sample; ROC-AUC is binary or macro one-vs-rest.
    """
    classes = int(max(int(labels.max()) + 1, probabilities.shape[1]))
    predicted = np.argmax(probabilities, axis=1)
    loss = -np.log(np.clip(probabilities[np.arange(len(labels)), labels], 1e-12, 1.0))

    def per_class(idx: np.ndarray) -> tuple[np.ndarray, np.ndarray, np.ndarray, np.ndarray]:
        y, p = labels[idx], predicted[idx]
        support = np.bincount(y, minlength=classes).astype(np.float64)
        called = np.bincount(p, minlength=classes).astype(np.float64)
        hit = np.bincount(y[y == p], minlength=classes).astype(np.float64)
        return support, called, hit, support > 0

    def recall(idx: np.ndarray) -> float:
        support, _, hit, present = per_class(idx)
        return float(np.mean(hit[present] / support[present]))

    def precision(idx: np.ndarray) -> float:
        _, called, hit, present = per_class(idx)
        return float(np.mean(np.where(called[present] > 0, hit[present] / np.maximum(called[present], 1), 0.0)))

    def f1(idx: np.ndarray) -> float:
        support, called, hit, present = per_class(idx)
        denominator = (support + called)[present]
        return float(np.mean(2.0 * hit[present] / denominator))

    def auc(idx: np.ndarray) -> float:
        y, prob = labels[idx], probabilities[idx]
        if prob.shape[1] == 2:
            return auc_binary(prob[:, 1], y == 1)
        scores: list[float] = [auc_binary(prob[:, k], y == k) for k in range(prob.shape[1])]
        finite = [v for v in scores if math.isfinite(v)]
        return sum(finite) / len(finite) if finite else float("nan")

    def accuracy(idx: np.ndarray) -> float:
        return int(np.count_nonzero(predicted[idx] == labels[idx])) / len(idx)

    def mean_loss(idx: np.ndarray) -> float:
        return float(np.mean(loss[idx]))

    stats: dict[str, Callable[[np.ndarray], float]] = {
        "accuracy": accuracy,
        "balanced_accuracy": recall,
        "macro_recall": recall,
        "macro_precision": precision,
        "macro_f1": f1,
        "log_loss": mean_loss,
    }
    if len(labels) * probabilities.shape[1] <= MAX_AUC_CELLS:
        stats["roc_auc"] = auc
    return stats
