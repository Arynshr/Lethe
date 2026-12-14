import numpy as np

from lethe_worker.datareader import Rows
from lethe_worker.evaluation import candidate_evaluation, influence_precheck
from lethe_worker.reference_cache import REFERENCE_CACHE
from lethe_worker.templates import Params, train


def _rows(x: np.ndarray, y: np.ndarray) -> Rows:
    return Rows(x.astype(np.float32), y.astype(np.int64), np.arange(len(y)), len(y))


def test_precheck_reports_signed_membership_and_holdout_member_rate() -> None:
    rng = np.random.default_rng(31)
    x = rng.normal(size=(160, 4)).astype(np.float32)
    y = (x[:, 0] > 0).astype(np.int64)
    params = Params(epochs=5, batch_size=32, seed=7)
    base, _ = train("logreg_softmax", x, y, params)
    metrics = influence_precheck(
        base,
        _rows(x[:20], y[:20]),
        _rows(x[20:120], y[20:120]),
        _rows(x[120:], y[120:]),
        seed=7,
        bootstrap_b=100,
        confidence=0.95,
    )
    assert -1 <= metrics["influence.mia_advantage"] <= 1
    assert "base.holdout.member_rate" in metrics
    assert (
        metrics["influence.mia_advantage"] == metrics["base.forget.member_rate"] - metrics["base.holdout.member_rate"]
    )


def test_precheck_reference_is_reused_by_candidate_evaluation_only_for_same_identity() -> None:
    rng = np.random.default_rng(11)
    x = rng.normal(size=(180, 4)).astype(np.float32)
    y = (x[:, 0] > 0).astype(np.int64)
    params = Params(epochs=5, batch_size=32, seed=7)
    base, _ = train("logreg_softmax", x[:140], y[:140], params)
    retained = _rows(x[20:140], y[20:140])
    forgotten = _rows(x[:20], y[:20])
    holdout = _rows(x[140:], y[140:])
    REFERENCE_CACHE.clear()
    pre = influence_precheck(
        base,
        forgotten,
        retained,
        holdout,
        seed=7,
        bootstrap_b=100,
        confidence=0.95,
        template="logreg_softmax",
        parameters=params,
        reference_identity=("base-v1", "forget-a"),
    )
    assert "influence.holdout.prediction_divergence" in pre
    assert REFERENCE_CACHE.misses == 1
    candidate_evaluation(
        base,
        base,
        retained,
        forgotten,
        holdout,
        template="logreg_softmax",
        parameters=params,
        seed=7,
        bootstrap_b=100,
        confidence=0.95,
        reference_identity=("base-v1", "forget-a"),
    )
    assert (REFERENCE_CACHE.misses, REFERENCE_CACHE.hits) == (1, 1)
    candidate_evaluation(
        base,
        base,
        retained,
        forgotten,
        holdout,
        template="logreg_softmax",
        parameters=params,
        seed=7,
        bootstrap_b=100,
        confidence=0.95,
        reference_identity=("base-v1", "forget-b"),
    )
    assert REFERENCE_CACHE.misses == 2


def test_precheck_keeps_supporting_metrics_when_reference_cannot_train() -> None:
    rng = np.random.default_rng(23)
    x = rng.normal(size=(80, 4)).astype(np.float32)
    y = np.r_[np.zeros(40, dtype=np.int64), np.ones(40, dtype=np.int64)]
    params = Params(epochs=5, batch_size=32, seed=7)
    base, _ = train("logreg_softmax", x, y, params)
    metrics = influence_precheck(
        base,
        _rows(x[:20], y[:20]),
        _rows(x[40:60], y[40:60]),
        _rows(x[60:], y[60:]),
        seed=7,
        bootstrap_b=100,
        confidence=0.95,
        template="logreg_softmax",
        parameters=params,
    )
    assert "influence.loss_gap" in metrics
    assert "influence.holdout.prediction_divergence" not in metrics


def test_backdoor_probe_with_no_eligible_holdout_rows_is_explicitly_unavailable() -> None:
    rng = np.random.default_rng(17)
    x = rng.normal(size=(100, 4)).astype(np.float32)
    y = np.r_[np.zeros(50, dtype=np.int64), np.ones(50, dtype=np.int64)]
    model, _ = train("logreg_softmax", x, y, Params(epochs=5))
    metrics = influence_precheck(
        model,
        _rows(x[:20], y[:20]),
        _rows(x[20:70], y[20:70]),
        _rows(x[70:], np.ones(30, dtype=np.int64)),
        seed=7,
        bootstrap_b=100,
        confidence=0.95,
        probe=([0], [1.0], 1),
    )
    assert metrics["counts.probe_eligible"] == 0
    assert "base.probe.asr" not in metrics
