import numpy as np
import pytest
from safetensors.numpy import load, save

from lethe_worker import naive_bayes
from lethe_worker.datareader import Rows
from lethe_worker.errors import InvalidResultError
from lethe_worker.evaluation import baseline
from lethe_worker.templates import Params, probabilities, train


def _blobs(seed: int, per: int = 80, classes: int = 3, features: int = 5) -> tuple[np.ndarray, np.ndarray]:
    rng = np.random.default_rng(seed)
    centres = rng.normal(0, 2.5, (classes, features))
    x = np.vstack([rng.normal(c, 1.0, (per, features)) for c in centres])
    return x.astype(np.float32), np.repeat(np.arange(classes), per).astype(np.int64)


def _tensors(model: bytes) -> dict[str, np.ndarray]:
    return {k: np.asarray(v, dtype=np.float64) for k, v in load(model).items()}


def test_trains_and_is_accurate_and_deterministic() -> None:
    x, y = _blobs(1)
    a, metrics = train("gaussian_nb", x, y, Params())
    b, _ = train("gaussian_nb", x, y, Params())
    # Safetensors bytes include noncanonical metadata ordering; determinism is
    # about the fitted tensors and predictions, not their serialized byte layout.
    assert _tensors(a).keys() == _tensors(b).keys()
    for name, tensor in _tensors(a).items():
        assert np.array_equal(tensor, _tensors(b)[name]), name
    assert metrics["train_accuracy"] > 0.9
    p = probabilities(a, x)
    assert p.shape == (len(y), 3) and np.allclose(p.sum(axis=1), 1.0) and np.isfinite(p).all()


def test_decrement_equals_retraining_on_remaining_rows() -> None:
    x, y = _blobs(2)
    full, _ = train("gaussian_nb", x, y, Params())
    forget = np.zeros(len(y), dtype=bool)
    forget[[0, 3, 7, 90, 95, 170]] = True
    removed = naive_bayes.decrement(_tensors(full), x[forget].astype(np.float64), y[forget])
    retrained = _tensors(train("gaussian_nb", x[~forget], y[~forget], Params())[0])
    for name in ("nb_count", "nb_sum", "nb_sumsq"):
        assert np.allclose(removed[name], retrained[name], rtol=0, atol=1e-9), name
    model = save({k: np.ascontiguousarray(v) for k, v in removed.items()})
    assert np.allclose(
        probabilities(model, x),
        probabilities(save({k: np.ascontiguousarray(v) for k, v in retrained.items()}), x),
        atol=1e-9,
    )


def test_decrement_refuses_to_empty_a_class_or_accept_bad_input() -> None:
    x, y = _blobs(3, per=4)
    tensors = _tensors(train("gaussian_nb", x, y, Params())[0])
    with pytest.raises(InvalidResultError):
        naive_bayes.decrement(tensors, x[y == 0].astype(np.float64), y[y == 0])
    with pytest.raises(InvalidResultError):
        naive_bayes.decrement(tensors, np.zeros((0, 5)), np.zeros(0, dtype=np.int64))
    with pytest.raises(InvalidResultError):
        naive_bayes.decrement(tensors, x[:1].astype(np.float64), np.array([9]))


def test_unlearned_model_no_longer_reflects_removed_cluster_rows() -> None:
    x, y = _blobs(4, per=60, classes=2, features=3)
    poison = np.arange(10)  # class-0 rows relabelled to class 1 and planted far away
    xp, yp = x.copy(), y.copy()
    xp[poison] = 9.0
    yp[poison] = 1
    model, _ = train("gaussian_nb", xp, yp, Params())
    before = probabilities(model, np.full((1, 3), 9.0, dtype=np.float32))[0, 1]
    cleaned = naive_bayes.decrement(_tensors(model), xp[poison].astype(np.float64), yp[poison])
    after = probabilities(
        save({k: np.ascontiguousarray(v) for k, v in cleaned.items()}), np.full((1, 3), 9.0, dtype=np.float32)
    )[0, 1]
    assert before > 0.99 and after != before


def test_evidence_baseline_runs_on_naive_bayes_with_auc() -> None:
    x_all, y_all = _blobs(5, per=100, classes=2)
    order = np.random.default_rng(0).permutation(len(y_all))
    x, y, xv, yv = x_all[order[:120]], y_all[order[:120]], x_all[order[120:]], y_all[order[120:]]
    model, _ = train("gaussian_nb", x, y, Params())
    rows = Rows(xv, yv, np.arange(len(yv)), len(yv))
    out = baseline(model, {"val": rows}, seed=1, bootstrap_b=50, confidence=0.9)
    assert out["base.val.roc_auc"] > 0.9 and out["base.val.accuracy.ci_low"] <= out["base.val.accuracy"]


def test_bounds_reject_too_many_features_and_accept_the_documented_maximum() -> None:
    rng = np.random.default_rng(0)
    y = np.repeat(np.arange(20), 3).astype(np.int64)
    train("gaussian_nb", rng.normal(size=(60, 128)).astype(np.float32), y, Params())  # 20 * 257 = 5140 <= 5200
    with pytest.raises(InvalidResultError):
        train("gaussian_nb", rng.normal(size=(60, 129)).astype(np.float32), y, Params())


def test_candidate_evaluation_accepts_single_model_templates() -> None:
    from lethe_worker.evaluation import evaluate

    x, y = _blobs(7, per=60, classes=3)
    base, _ = train("gaussian_nb", x, y, Params())
    keep = np.arange(len(y)) % 5 != 0
    cand, _ = train("gaussian_nb", x[keep], y[keep], Params())
    m = evaluate(
        base,
        cand,
        Rows(x[keep], y[keep], np.arange(int(keep.sum()), dtype=np.int64), len(y)),
        Rows(x[~keep], y[~keep], np.arange(int((~keep).sum()), dtype=np.int64), len(y)),
        seed=0,
    )
    assert m["retain_acc"] > 0.8 and np.isfinite(m["mia_advantage"])
    mlp, _ = train("mlp_small", x, y, Params(hidden_units=8))
    assert (
        evaluate(mlp, mlp, Rows(x, y, np.arange(len(y)), len(y)), Rows(x[:5], y[:5], np.arange(5), len(y)), seed=0)[
            "retain_acc"
        ]
        > 0.5
    )
