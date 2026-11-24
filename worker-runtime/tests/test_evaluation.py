"""Platform evaluation on tiny synthetic data: finite metrics, bounded MIA, forgetting visible numerically."""

from __future__ import annotations

import numpy as np
import pytest

from lethe_worker.datareader import Rows
from lethe_worker.errors import InvalidResultError
from lethe_worker.evaluation import evaluate, mia_advantage
from lethe_worker.train import fit


def _model(x: np.ndarray, y: np.ndarray) -> bytes:
    model, _ = fit(x, y, seed=0, max_iter=200)
    return model


def _rows(x: np.ndarray, y: np.ndarray) -> Rows:
    return Rows(x, y, np.arange(len(x), dtype=np.int64), len(x))


def _blobs() -> tuple[np.ndarray, np.ndarray]:
    r = np.random.default_rng(5)
    x = np.vstack([r.normal(-2, 1, (100, 4)), r.normal(2, 1, (100, 4))]).astype(np.float32)
    return x, np.array([0] * 100 + [1] * 100, dtype=np.int64)


def test_metrics_are_finite_bounded_and_complete() -> None:
    x, y = _blobs()
    m = evaluate(_model(x, y), _model(x, y), _rows(x[:150], y[:150]), _rows(x[150:], y[150:]), seed=0)
    assert set(m) == {
        "forget_acc",
        "base_forget_acc",
        "retain_acc",
        "base_retain_acc",
        "mia_advantage",
        "base_mia_advantage",
        "forgotten_rows",
        "retained_rows",
    }
    assert all(np.isfinite(v) for v in m.values())
    assert 0.0 <= m["mia_advantage"] <= 0.5 and m["forgotten_rows"] == 50.0


def test_forget_accuracy_drops_after_removing_influence_of_mislabelled_rows() -> None:
    x, y = _blobs()
    bad = np.arange(0, 20)  # rows whose labels were flipped in the base training data
    y_poison = y.copy()
    y_poison[bad] = 1
    base = _model(x, y_poison)
    cand = _model(np.delete(x, bad, axis=0), np.delete(y_poison, bad))
    keep = np.setdiff1d(np.arange(len(x)), bad)
    m = evaluate(base, cand, _rows(x[keep], y_poison[keep]), _rows(x[bad], y_poison[bad]), seed=0)
    assert m["forget_acc"] <= m["base_forget_acc"]
    assert abs(m["retain_acc"] - m["base_retain_acc"]) < 0.05  # retain accuracy stays stable


def test_mia_is_zero_for_identical_loss_distributions() -> None:
    a = np.linspace(0.1, 1.0, 50)
    assert mia_advantage(a, a) < 0.05


def test_mia_is_high_when_distributions_separate() -> None:
    assert abs(mia_advantage(np.full(20, 5.0), np.full(20, 0.1)) - 0.5) < 1e-9


def test_labels_outside_model_classes_are_rejected() -> None:
    x, y = _blobs()
    with pytest.raises(InvalidResultError):
        evaluate(_model(x, y), _model(x, y), _rows(x, y), _rows(x[:5], np.full(5, 7, dtype=np.int64)), seed=0)
