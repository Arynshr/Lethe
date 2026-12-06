import itertools

import numpy as np
import pytest

from lethe_worker.datareader import Rows
from lethe_worker.evaluation import baseline
from lethe_worker.statistics import auc_binary, classification_statistics, percentile_interval
from lethe_worker.templates import Params, train


def _rows(x: np.ndarray, y: np.ndarray) -> Rows:
    return Rows(x.astype(np.float32), y.astype(np.int64), np.arange(len(y)), len(y))


def _noisy(seed: int, n: int = 120) -> tuple[np.ndarray, np.ndarray]:
    rng = np.random.default_rng(seed)
    x = np.vstack([rng.normal(-0.4, 1.0, (n, 3)), rng.normal(0.4, 1.0, (n, 3))])
    return x, np.array([0] * n + [1] * n)


def test_auc_matches_pairwise_definition_with_ties() -> None:
    score = np.array([0.1, 0.4, 0.4, 0.8, 0.8, 0.9, 0.2])
    positive = np.array([0, 0, 1, 1, 0, 1, 0], dtype=bool)
    pairs = [
        (1.0 if p > n else 0.5 if p == n else 0.0) for p, n in itertools.product(score[positive], score[~positive])
    ]
    assert abs(auc_binary(score, positive) - float(np.mean(pairs))) < 1e-12
    assert np.isnan(auc_binary(score, np.ones(len(score), dtype=bool)))


def test_perfect_and_inverted_separation() -> None:
    labels = np.array([0, 0, 1, 1])
    perfect = np.array([[0.9, 0.1], [0.8, 0.2], [0.3, 0.7], [0.1, 0.9]])
    stats = classification_statistics(perfect, labels)
    idx = np.arange(4)
    assert stats["roc_auc"](idx) == 1.0 and stats["roc_auc"](idx[::-1]) == 1.0
    assert classification_statistics(perfect[:, ::-1], labels)["roc_auc"](idx) == 0.0


def test_macro_metric_intervals_are_not_degenerate() -> None:
    x, y = _noisy(3)
    model, _ = train(
        "logreg_softmax", x.astype(np.float32), y, Params(epochs=5, batch_size=32, learning_rate=0.05, seed=2)
    )
    xv, yv = _noisy(4, 60)
    out = baseline(model, {"val": _rows(xv, yv)}, seed=5, bootstrap_b=200, confidence=0.9)
    for metric in ("balanced_accuracy", "macro_f1", "macro_precision", "macro_recall", "roc_auc", "accuracy"):
        base = f"base.val.{metric}"
        assert out[f"{base}.ci_low"] < out[base] + 1e-9 and out[f"{base}.ci_low"] < out[f"{base}.ci_high"], metric
        assert 0.0 <= out[f"{base}.ci_low"] <= out[f"{base}.ci_high"] <= 1.0
    assert out["base.val.roc_auc"] > 0.6
    assert baseline(model, {"val": _rows(xv, yv)}, seed=5, bootstrap_b=200, confidence=0.9) == out  # deterministic


def test_single_class_set_omits_roc_auc_but_keeps_other_metrics() -> None:
    x, y = _noisy(3)
    model, _ = train(
        "logreg_softmax", x.astype(np.float32), y, Params(epochs=3, batch_size=32, learning_rate=0.05, seed=2)
    )
    one = _rows(x[:40], np.zeros(40))
    out = baseline(model, {"val": one}, seed=1, bootstrap_b=50, confidence=0.9)
    assert "base.val.roc_auc" not in out and "base.val.accuracy" in out


def test_interval_rejects_mostly_undefined_statistic() -> None:
    def undefined(sample: np.ndarray) -> float:
        return float("nan") if len(set(sample.tolist())) > 1 else 1.0

    with pytest.raises(ValueError):
        percentile_interval(np.arange(10), undefined, seed=1, samples=20, confidence=0.9)
