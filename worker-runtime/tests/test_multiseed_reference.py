import dataclasses

import numpy as np
import pytest
from pydantic import ValidationError

from lethe_worker.datareader import Rows
from lethe_worker.errors import InvalidResultError
from lethe_worker.evaluation import aggregate_reference_runs, candidate_evaluation
from lethe_worker.models import EvaluationProfile
from lethe_worker.reference_cache import REFERENCE_CACHE, ReferenceCache
from lethe_worker.templates import Params, train

TEMPLATE = "mlp_small"


def _rows(x: np.ndarray, y: np.ndarray) -> Rows:
    return Rows(x, y, np.arange(len(y), dtype=np.int64), len(y))


def _setup(seed: int = 9) -> tuple[bytes, bytes, Rows, Rows, Rows, Params]:
    rng = np.random.default_rng(seed)
    x = np.vstack([rng.normal(-0.5, 1.0, (90, 4)), rng.normal(0.5, 1.0, (90, 4))]).astype(np.float32)
    y = np.array([0] * 90 + [1] * 90, dtype=np.int64)
    params = Params(epochs=6, batch_size=32, learning_rate=0.05, seed=4, hidden_units=8)
    base, _ = train(TEMPLATE, x, y, params)
    retained = _rows(x[12:150], y[12:150])
    candidate, _ = train(TEMPLATE, retained.x, retained.y, params)
    return base, candidate, retained, _rows(x[:12], y[:12]), _rows(x[150:], y[150:]), params


def _run(seeds: int, params: Params, setup: tuple[bytes, bytes, Rows, Rows, Rows, Params]) -> dict[str, float]:
    base, candidate, retained, forgotten, holdout, _ = setup
    return candidate_evaluation(
        base, candidate, retained, forgotten, holdout, template=TEMPLATE, parameters=params,
        seed=4, bootstrap_b=30, confidence=0.9, reference_seeds=seeds,
    )  # fmt: skip


def _ref_keys(metrics: dict[str, float]) -> list[str]:
    return [k for k in metrics if k.startswith(("ref.", "gap."))]


def test_single_seed_is_the_default_behaviour() -> None:
    setup = _setup()
    base, candidate, retained, forgotten, holdout, params = setup
    default = candidate_evaluation(
        base, candidate, retained, forgotten, holdout, template=TEMPLATE, parameters=params,
        seed=4, bootstrap_b=30, confidence=0.9,
    )  # fmt: skip
    assert default == _run(1, params, setup)


def test_multi_seed_reports_mean_point_and_envelope_interval() -> None:
    setup = _setup()
    params = setup[5]
    singles = [_run(1, dataclasses.replace(params, seed=params.seed + k), setup) for k in range(3)]
    combined = _run(3, params, setup)
    assert any(singles[0][k] != singles[1][k] for k in _ref_keys(singles[0]) if not k.endswith(".n")), (
        "seeds must matter"
    )
    for key in _ref_keys(combined):
        values = [s[key] for s in singles]
        if key.endswith(".ci_low"):
            assert combined[key] == min(values), key
        elif key.endswith(".ci_high"):
            assert combined[key] == max(values), key
        elif key.endswith(".n"):
            assert combined[key] == values[0], key
        else:
            assert combined[key] == pytest.approx(float(np.mean(values))), key
    for key in ("ref.holdout.accuracy", "gap.forget.accuracy", "ref.holdout.prediction_divergence"):
        assert combined[f"{key}.ci_low"] <= combined[key] <= combined[f"{key}.ci_high"], key
        assert combined[f"{key}.ci_low"] <= min(s[f"{key}.ci_low"] for s in singles) + 1e-12


def test_metrics_that_do_not_involve_the_reference_are_unchanged_by_extra_seeds() -> None:
    setup = _setup()
    one, three = _run(1, setup[5], setup), _run(3, setup[5], setup)
    assert set(one) == set(three)
    for key in set(one) - set(_ref_keys(one)):
        assert one[key] == three[key], key


def test_seed_count_is_bounded() -> None:
    setup = _setup()
    for bad in (0, 6, -1):
        with pytest.raises(InvalidResultError):
            _run(bad, setup[5], setup)
    with pytest.raises(InvalidResultError):
        aggregate_reference_runs([{"ref.a": 1.0}, {"ref.b": 1.0}])


def test_second_evaluation_reuses_every_reference_model() -> None:
    setup = _setup()
    REFERENCE_CACHE.clear()
    first = _run(3, setup[5], setup)
    assert (REFERENCE_CACHE.misses, REFERENCE_CACHE.hits) == (3, 0)
    again = _run(3, setup[5], setup)
    assert (REFERENCE_CACHE.misses, REFERENCE_CACHE.hits) == (3, 3) and again == first
    REFERENCE_CACHE.clear()
    assert _run(3, setup[5], setup) == first  # cached and recomputed results are identical (deterministic training)


def test_cache_key_covers_training_bytes_hyperparameters_and_seed() -> None:
    setup = _setup()
    base, candidate, retained, forgotten, holdout, params = setup
    REFERENCE_CACHE.clear()
    _run(1, params, setup)
    changed_x = retained.x.copy()
    changed_x[0, 0] += 1.0
    variants: list[tuple[Rows, Params]] = [
        (_rows(changed_x, retained.y), params),
        (retained, dataclasses.replace(params, l2=params.l2 * 2)),
        (retained, dataclasses.replace(params, seed=params.seed + 1)),
    ]
    for rows, parameters in variants:
        before = REFERENCE_CACHE.misses
        candidate_evaluation(
            base, candidate, rows, forgotten, holdout, template=TEMPLATE, parameters=parameters,
            seed=4, bootstrap_b=10, confidence=0.9,
        )  # fmt: skip
        assert REFERENCE_CACHE.misses == before + 1


def test_cache_is_bounded_lru_and_memory_only() -> None:
    cache = ReferenceCache(max_entries=2)
    x, y, params = np.zeros((4, 2), dtype=np.float32), np.zeros(4, dtype=np.int64), Params()
    calls: list[int] = []

    def trainer(tag: int):  # noqa: ANN202
        def run() -> bytes:
            calls.append(tag)
            return bytes([tag])

        return run

    for tag in range(3):
        cache.get_or_train("t", x + tag, y, params, trainer(tag))
    assert len(cache) == 2 and calls == [0, 1, 2]
    cache.get_or_train("t", x + 2, y, params, trainer(9))  # most recent survives
    cache.get_or_train("t", x + 0, y, params, trainer(0))  # oldest was evicted: recomputed
    assert calls == [0, 1, 2, 0]
    with pytest.raises(ValueError):
        ReferenceCache(0)


def test_profile_accepts_one_to_five_seeds_and_defaults_to_one() -> None:
    wire = dict(
        id="default", version="1", min_forget_n=10, bootstrap_b=100, confidence=0.95, retain_sample=100,
        loss_margin=0.02, mia_margin=0.02, asr_floor=0.1, retain_drop_max=0.02,
    )  # fmt: skip
    assert EvaluationProfile.model_validate(wire).reference_seeds == 1
    assert EvaluationProfile.model_validate({**wire, "reference_seeds": 5}).reference_seeds == 5
    for bad in (0, 6):
        with pytest.raises(ValidationError):
            EvaluationProfile.model_validate({**wire, "reference_seeds": bad})
