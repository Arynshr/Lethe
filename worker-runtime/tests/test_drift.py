"""KS drift detector: no false alarm on identical distributions, detects shift, rejects bad input."""

from __future__ import annotations

import numpy as np
import pytest

from lethe_worker.drift import MAX_SAMPLES, MIN_SAMPLES, bounded, ks_drift, load_batch
from lethe_worker.errors import InvalidResultError


def _rng() -> np.random.Generator:
    return np.random.default_rng(1234)


def test_same_distribution_does_not_trigger() -> None:
    r = _rng()
    res = ks_drift(r.normal(size=(2000, 3)), r.normal(size=(2000, 3)))
    assert not res.triggered and res.p_value > 0.01 and 0.0 <= res.score < 0.1


def test_mean_shift_triggers() -> None:
    r = _rng()
    res = ks_drift(r.normal(size=(2000, 3)), r.normal(loc=0.5, size=(2000, 3)))
    assert res.triggered and res.score > 0.1 and res.p_value < 1e-6 and res.features == 3


def test_identical_batches_score_zero() -> None:
    x = _rng().normal(size=(100, 2))
    res = ks_drift(x, x.copy())
    assert res.score == 0.0 and res.p_value == 1.0 and not res.triggered


def test_one_dimensional_input_is_accepted() -> None:
    r = _rng()
    assert ks_drift(r.normal(size=500), r.normal(size=500)).features == 1


@pytest.mark.parametrize("bad", [np.full((100, 2), np.nan), np.full((100, 2), np.inf)])
def test_non_finite_is_rejected(bad: np.ndarray) -> None:  # type: ignore[type-arg]
    with pytest.raises(InvalidResultError):
        ks_drift(_rng().normal(size=(100, 2)), bad)


def test_too_small_and_mismatched_shapes_are_rejected() -> None:
    r = _rng()
    with pytest.raises(InvalidResultError):
        ks_drift(r.normal(size=(MIN_SAMPLES - 1, 2)), r.normal(size=(100, 2)))
    with pytest.raises(InvalidResultError):
        ks_drift(r.normal(size=(100, 2)), r.normal(size=(100, 3)))


@pytest.mark.parametrize("alpha", [0.0, 1.0, -0.1, 2.0])
def test_alpha_out_of_range_is_rejected(alpha: float) -> None:
    r = _rng()
    with pytest.raises(InvalidResultError):
        ks_drift(r.normal(size=(100, 1)), r.normal(size=(100, 1)), alpha=alpha)


def test_bounded_is_identity_below_cap_and_deterministic_above() -> None:
    small = np.zeros((10, 2), dtype=np.float32)
    assert bounded(small) is small
    big = np.arange((MAX_SAMPLES + 5) * 2, dtype=np.float32).reshape(-1, 2)
    out = bounded(big)
    assert out.shape[0] <= MAX_SAMPLES and np.array_equal(out, bounded(big))


def test_load_batch_accepts_x_only_and_rejects_other_shapes() -> None:
    from safetensors.numpy import save

    ok = save({"X": np.zeros((40, 3), dtype=np.float32)})
    assert load_batch(ok).shape == (40, 3)
    for bad in (
        save({"X": np.zeros((40, 3), dtype=np.float64)}),
        save({"X": np.zeros(40, dtype=np.float32)}),
        save({"Z": np.zeros((40, 3), dtype=np.float32)}),
        b"not safetensors",
    ):
        with pytest.raises(InvalidResultError):
            load_batch(bad)
