import numpy as np

from lethe_worker.datareader import Rows
from lethe_worker.evaluation import candidate_evaluation
from lethe_worker.templates import Params, train


def _rows(x: np.ndarray, y: np.ndarray, start: int = 0) -> Rows:
    return Rows(x.astype(np.float32), y.astype(np.int64), np.arange(start, start + len(y)), start + len(y))


def test_candidate_evaluation_reports_reference_intervals_without_artifact() -> None:
    rng = np.random.default_rng(9)
    x = np.vstack([rng.normal(-1, 0.5, (80, 4)), rng.normal(1, 0.5, (80, 4))]).astype(np.float32)
    y = np.array([0] * 80 + [1] * 80, dtype=np.int64)
    params = Params(epochs=5, batch_size=32, learning_rate=0.05, seed=4)
    base, _ = train("logreg_softmax", x, y, params)
    retained = _rows(x[10:130], y[10:130])
    candidate, _ = train("logreg_softmax", retained.x, retained.y, params)
    forgotten = _rows(x[:10], y[:10])
    holdout = _rows(x[130:], y[130:])
    metrics = candidate_evaluation(
        base,
        candidate,
        retained,
        forgotten,
        holdout,
        template="logreg_softmax",
        parameters=params,
        seed=4,
        bootstrap_b=20,
        confidence=0.9,
    )
    for name in (
        "base.retain.accuracy",
        "cand.retain.accuracy",
        "ref.retain.accuracy",
        "delta.retain.accuracy",
        "gap.forget.accuracy",
        "cand.forget.mia_advantage",
        "cand.holdout.member_rate",
        "cand.holdout.acc_gap",
        "ref.holdout.prediction_divergence",
    ):
        assert name in metrics
        assert f"{name}.ci_low" in metrics
        assert f"{name}.ci_high" in metrics
        assert f"{name}.n" in metrics
    assert metrics["cand.forget.mia_advantage"] == (
        metrics["cand.forget.member_rate"] - metrics["cand.holdout.member_rate"]
    )


def test_probe_reports_paired_attack_success_change_and_reference_gap() -> None:
    rng = np.random.default_rng(12)
    x = np.vstack([rng.normal(-1, 0.5, (80, 4)), rng.normal(1, 0.5, (80, 4))]).astype(np.float32)
    y = np.array([0] * 80 + [1] * 80, dtype=np.int64)
    params = Params(epochs=5, batch_size=32, learning_rate=0.05, seed=4)
    base, _ = train("logreg_softmax", x, y, params)
    retained = _rows(x[10:130], y[10:130])
    reference, _ = train("logreg_softmax", retained.x, retained.y, params)
    metrics = candidate_evaluation(
        base,
        reference,
        retained,
        _rows(x[:10], y[:10]),
        _rows(x[130:], y[130:]),
        template="logreg_softmax",
        parameters=params,
        seed=4,
        bootstrap_b=50,
        confidence=0.9,
        probe=([0], [1.0], 0),
    )
    assert metrics["delta.probe.asr"] == metrics["cand.probe.asr"] - metrics["base.probe.asr"]
    assert metrics["delta.probe.asr.n"] == 30
    assert metrics["delta.probe.asr.ci_low"] <= metrics["delta.probe.asr.ci_high"]
    assert metrics["gap.probe.asr"] == 0
    assert metrics["gap.probe.asr.ci_low"] == metrics["gap.probe.asr.ci_high"] == 0
