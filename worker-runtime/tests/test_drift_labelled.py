"""Labelled drift comparison (ADR-0015): current model vs rollback target accuracy on the same rows."""

from __future__ import annotations

import numpy as np
import pytest
from numpy.typing import NDArray

from lethe_worker.drift import MIN_SAMPLES, labelled_comparison, load_batch_xy
from lethe_worker.errors import InvalidResultError
from lethe_worker.serialization import canonical_save


def _probs(correct: NDArray[np.bool_], y: NDArray[np.int64], classes: int = 2) -> NDArray[np.float64]:
    """Probabilities whose argmax equals the label where `correct`, and a different class elsewhere."""
    wrong = (y + 1) % classes
    pick = np.where(correct, y, wrong)
    out = np.full((len(y), classes), 0.1 / (classes - 1))
    out[np.arange(len(y)), pick] = 0.9
    return out


def _y(n: int = 400) -> NDArray[np.int64]:
    return np.random.default_rng(3).integers(0, 2, n).astype(np.int64)


def test_better_rollback_target_has_an_interval_above_zero() -> None:
    y = _y()
    rng = np.random.default_rng(5)
    cur = _probs(rng.random(len(y)) < 0.60, y)
    rb = _probs(rng.random(len(y)) < 0.85, y)
    m = labelled_comparison(cur, rb, y, seed=1, samples=500, confidence=0.95)
    assert m["batch.n"] == len(y) and m["batch.rollback.accuracy"] > m["batch.current.accuracy"]
    assert 0 < m["batch.delta.accuracy.ci_low"] <= m["batch.delta.accuracy"] <= m["batch.delta.accuracy.ci_high"]


def test_equivalent_models_have_an_interval_straddling_zero() -> None:
    y = _y()
    p = _probs(np.random.default_rng(9).random(len(y)) < 0.8, y)
    m = labelled_comparison(p, p.copy(), y, seed=1, samples=500, confidence=0.95)
    assert (
        m["batch.delta.accuracy"] == 0.0 and m["batch.delta.accuracy.ci_low"] <= 0 <= m["batch.delta.accuracy.ci_high"]
    )


def test_a_worse_target_never_looks_like_a_regression() -> None:
    y = _y()
    rng = np.random.default_rng(2)
    m = labelled_comparison(
        _probs(rng.random(len(y)) < 0.9, y),
        _probs(rng.random(len(y)) < 0.6, y),
        y,
        seed=1,
        samples=500,
        confidence=0.95,
    )
    assert m["batch.delta.accuracy.ci_high"] < 0


def test_without_a_rollback_target_only_the_current_model_is_scored() -> None:
    y = _y()
    m = labelled_comparison(_probs(np.ones(len(y), dtype=bool), y), None, y, seed=1, samples=200, confidence=0.9)
    assert set(m) == {"batch.n", "batch.current.accuracy"} and m["batch.current.accuracy"] == 1.0


def test_comparison_is_deterministic_and_seeded() -> None:
    y = _y()
    rng = np.random.default_rng(4)
    cur, rb = _probs(rng.random(len(y)) < 0.6, y), _probs(rng.random(len(y)) < 0.7, y)
    a = labelled_comparison(cur, rb, y, seed=11, samples=300, confidence=0.95)
    assert a == labelled_comparison(cur, rb, y, seed=11, samples=300, confidence=0.95)
    assert a != labelled_comparison(cur, rb, y, seed=12, samples=300, confidence=0.95)


def test_rejects_unusable_input() -> None:
    y = _y(MIN_SAMPLES - 1)
    p = _probs(np.ones(len(y), dtype=bool), y)
    with pytest.raises(InvalidResultError):
        labelled_comparison(p, None, y, seed=1, samples=100, confidence=0.95)  # too small
    y = _y()
    with pytest.raises(InvalidResultError):
        labelled_comparison(_probs(np.ones(len(y), dtype=bool), y)[:-1], None, y, seed=1, samples=100, confidence=0.95)
    y2 = y.copy()
    y2[0] = 5  # label outside the model's two classes
    with pytest.raises(InvalidResultError):
        labelled_comparison(_probs(np.ones(len(y), dtype=bool), y), None, y2, seed=1, samples=100, confidence=0.95)


def _batch(**tensors: NDArray[np.generic]) -> bytes:
    return canonical_save(dict(tensors))


def test_load_batch_xy_accepts_unlabelled_and_labelled() -> None:
    x = np.zeros((40, 3), dtype=np.float32)
    assert load_batch_xy(_batch(X=x))[1] is None
    _, y = load_batch_xy(_batch(X=x, y=np.arange(40, dtype=np.int32) % 2))
    assert y is not None and y.dtype == np.int64 and y.shape == (40,)


@pytest.mark.parametrize(
    "y",
    [
        np.zeros(39, dtype=np.int64),  # wrong length
        np.zeros((40, 1), dtype=np.int64),  # wrong rank
        np.zeros(40, dtype=np.float32),  # wrong dtype
        np.full(40, -1, dtype=np.int64),  # negative label
    ],
)
def test_load_batch_xy_rejects_bad_labels(y: NDArray[np.generic]) -> None:
    with pytest.raises(InvalidResultError):
        load_batch_xy(_batch(X=np.zeros((40, 3), dtype=np.float32), y=y))
