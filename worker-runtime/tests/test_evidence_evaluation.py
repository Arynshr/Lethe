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
        "cand.holdout.acc_gap",
        "ref.holdout.prediction_divergence",
    ):
        assert name in metrics
        assert f"{name}.ci_low" in metrics
        assert f"{name}.ci_high" in metrics
        assert f"{name}.n" in metrics
