"""Seeded numpy-only aggregate metrics and percentile bootstrap intervals."""

from __future__ import annotations

from collections.abc import Callable

import numpy as np


def percentile_interval(
    values: np.ndarray,
    statistic: Callable[[np.ndarray], float],
    *,
    seed: int,
    samples: int,
    confidence: float,
) -> tuple[float, float, float, int]:
    if not (1 <= samples <= 2000 and 0 < confidence < 1) or not len(values):
        raise ValueError("bootstrap configuration is invalid")
    point = float(statistic(values))
    rng = np.random.default_rng(seed)
    estimates = np.empty(samples, dtype=np.float64)
    for index in range(samples):
        estimates[index] = statistic(values[rng.integers(0, len(values), len(values))])
    alpha = (1.0 - confidence) / 2.0
    low, high = np.quantile(estimates, [alpha, 1.0 - alpha])
    return point, float(low), float(high), len(values)


def classification_values(probabilities: np.ndarray, labels: np.ndarray) -> dict[str, np.ndarray]:
    predicted = np.argmax(probabilities, axis=1)
    classes = int(max(int(labels.max()) + 1, probabilities.shape[1]))
    correct = (predicted == labels).astype(np.float64)
    loss = -np.log(np.clip(probabilities[np.arange(len(labels)), labels], 1e-12, 1.0))
    recalls: list[float] = []
    precisions: list[float] = []
    for cls in range(classes):
        true = labels == cls
        called = predicted == cls
        recalls.append(float(np.count_nonzero(predicted[true] == cls) / np.count_nonzero(true)) if true.any() else 0.0)
        precisions.append(
            float(np.count_nonzero(labels[called] == cls) / np.count_nonzero(called)) if called.any() else 0.0
        )
    recall, precision = float(np.mean(recalls)), float(np.mean(precisions))
    f1 = 0.0 if precision + recall == 0 else 2 * precision * recall / (precision + recall)
    return {
        "accuracy": correct,
        "balanced_accuracy": np.full(len(labels), recall),
        "macro_precision": np.full(len(labels), precision),
        "macro_recall": np.full(len(labels), recall),
        "macro_f1": np.full(len(labels), f1),
        "log_loss": loss,
    }
