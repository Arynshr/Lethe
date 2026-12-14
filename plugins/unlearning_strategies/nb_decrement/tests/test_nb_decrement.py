from __future__ import annotations

from types import SimpleNamespace

import numpy as np
import pytest
from lethe_nb_decrement import core
from lethe_nb_decrement.strategy import NbDecrement
from safetensors.numpy import load

from lethe_worker import naive_bayes as worker_nb
from lethe_worker.datareader import Rows
from lethe_worker.templates import Params, probabilities, train


class Ctx:
    def __init__(self, model: bytes, rows: Rows, forgotten: np.ndarray) -> None:
        self.model, self.rows = model, rows
        self.classification = SimpleNamespace(
            forgotten_pos=forgotten, exclusion_json=lambda: b'{"version":1,"ids":["1"]}'
        )
        self.outputs: dict[str, bytes] = {}

    def read_input(self, *_args: object) -> bytes:
        return self.model

    def read_dataset(self, _spec: object) -> Rows:
        return self.rows

    def check(self) -> None:
        return None

    def write_output(self, kind: str, value: bytes) -> dict[str, object]:
        self.outputs[kind] = value
        return {"slot_id": "00000000-0000-0000-0000-000000000001", "checksum": "0" * 64, "size_bytes": len(value)}


SPEC = {"base_model": {"key": "models/m", "checksum": "0" * 64}, "dataset": {}, "strategy_params": {}}


def fixture(classes: int = 3, per: int = 80) -> tuple[bytes, Rows]:
    rng = np.random.default_rng(11)
    centres = rng.normal(0, 2.5, (classes, 5))
    x = np.vstack([rng.normal(c, 1.0, (per, 5)) for c in centres]).astype(np.float32)
    y = np.repeat(np.arange(classes), per).astype(np.int64)
    model, _ = train("gaussian_nb", x, y, Params())
    return model, Rows(x, y, np.arange(len(y), dtype=np.int64), len(y))


def test_manifest_declares_bounded_compatibility_and_numeric_exactness() -> None:
    manifest = NbDecrement().describe()
    assert manifest["compatible_templates"] == ["gaussian_nb@1"] and manifest["compatible_training_modes"] == [
        "standard"
    ]
    assert manifest["manifest_schema_version"] == "v2" and manifest["parameter_schema"] == {}
    # 1.1.0 declares exactness, but the platform stores `exact` only when the reference-retrain evaluation measures
    # equivalence (ADR-0014). The declaration alone never makes a repair exact.
    assert manifest["exact_unlearning"] is True and manifest["version"] == "1.1.0"


def test_output_equals_retraining_on_the_remaining_rows_and_is_canonical() -> None:
    base, rows = fixture()
    forgotten = np.array([0, 5, 9, 90, 100, 170, 171], dtype=np.int64)
    ctx = Ctx(base, rows, forgotten)
    out = NbDecrement().execute(SPEC, ctx)
    keep = ~np.isin(rows.pos, forgotten)
    retrained, _ = train("gaussian_nb", rows.x[keep], rows.y[keep], Params())
    got, want = load(ctx.outputs["model"]), load(retrained)
    assert set(got) == set(want)
    for name in ("nb_count", "nb_sum", "nb_sumsq"):
        assert np.allclose(got[name], want[name], rtol=0, atol=1e-9), name
    assert np.allclose(probabilities(ctx.outputs["model"], rows.x), probabilities(retrained, rows.x), atol=1e-9)
    assert out["path_taken"] == "nb_decrement" and set(ctx.outputs) == {"model", "exclusion_list"}
    assert out["metrics"]["strategy_steps"] == 1.0 and np.isfinite(out["metrics"]["forget_loss"])
    again = Ctx(base, rows, forgotten)
    NbDecrement().execute(SPEC, again)
    assert again.outputs["model"] == ctx.outputs["model"]  # canonical bytes: same input, same checksum


def test_plugin_math_matches_the_worker_template_implementation() -> None:
    base, rows = fixture()
    plugin = core.parse(base)
    worker = {k: np.asarray(v, dtype=np.float64) for k, v in load(base).items()}
    x = rows.x[:7].astype(np.float64)
    assert np.allclose(core.probabilities(plugin, x), worker_nb.probabilities(worker, x), atol=1e-12)
    removed_plugin = core.decrement(plugin, rows.x[:4], rows.y[:4])
    removed_worker = worker_nb.decrement(worker, rows.x[:4].astype(np.float64), rows.y[:4])
    for name in ("nb_count", "nb_sum", "nb_sumsq"):
        assert np.array_equal(removed_plugin[name], removed_worker[name]), name


def test_refuses_unsafe_inputs() -> None:
    base, rows = fixture()
    with pytest.raises(ValueError, match="no training rows"):
        NbDecrement().execute(SPEC, Ctx(base, rows, np.array([], dtype=np.int64)))
    with pytest.raises(ValueError, match="empty"):
        NbDecrement().execute(SPEC, Ctx(base, rows, rows.pos))
    with pytest.raises(ValueError, match="empty a class"):
        NbDecrement().execute(SPEC, Ctx(base, rows, np.flatnonzero(rows.y == 0).astype(np.int64)))
    with pytest.raises(ValueError, match="no parameters"):
        NbDecrement().execute({**SPEC, "strategy_params": {"steps": 3}}, Ctx(base, rows, np.array([0], dtype=np.int64)))
    logreg, _ = train("logreg_softmax", rows.x, rows.y, Params(epochs=2))
    with pytest.raises(ValueError, match="not a gaussian_nb"):
        NbDecrement().execute(SPEC, Ctx(logreg, rows, np.array([0], dtype=np.int64)))


def test_rejects_tampered_tensors() -> None:
    base, _ = fixture()
    tensors = {k: np.array(v) for k, v in core.parse(base).items()}
    bad = {**tensors, "nb_sum": tensors["nb_sum"][:, :2]}
    with pytest.raises(ValueError, match="inconsistent"):
        core.parse(core.encode(bad))
    nan = {
        **tensors,
        "nb_sumsq": np.where(
            np.arange(tensors["nb_sumsq"].size).reshape(tensors["nb_sumsq"].shape) == 0, np.nan, tensors["nb_sumsq"]
        ),
    }
    with pytest.raises(ValueError, match="non-finite"):
        core.parse(core.encode(nan))
    with pytest.raises(ValueError, match="smoothing"):
        core.parse(core.encode({**tensors, "nb_smoothing": np.array([0.0])}))
    with pytest.raises(ValueError, match="classes"):
        core.parse(core.encode({**tensors, "classes": np.array([0, 2, 3], dtype=np.int64)}))
    with pytest.raises(ValueError, match="statistics"):
        core.parse(core.encode({**tensors, "nb_count": np.array([0.0, 80.0, 80.0])}))
