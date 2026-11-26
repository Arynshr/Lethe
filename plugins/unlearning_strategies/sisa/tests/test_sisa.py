"""SISA numerics and resume behavior on tiny synthetic data generated at test time (SEC-DATA-12)."""

from __future__ import annotations

import hashlib
import json
from types import SimpleNamespace

import numpy as np
import pytest
from lethe_sisa.strategy import (
    Sisa,
    StrategyInputError,
    fit_shard,
    load_dataset,
    pack_state,
    predict,
    shard_indices,
    unlearn,
)
from safetensors.numpy import load, save


def _blobs(seed: int = 7, n: int = 120) -> tuple[np.ndarray, np.ndarray]:
    r = np.random.default_rng(seed)
    x = np.vstack([r.normal(-2, 1, (n // 2, 4)), r.normal(2, 1, (n // 2, 4))]).astype(np.float32)
    return x, np.array([0] * (n // 2) + [1] * (n // 2), dtype=np.int64)


class _Stop(InterruptedError):
    pass


class FakeCtx:
    """In-memory stand-in for the worker's ctx (the only handle a plugin receives)."""

    def __init__(self, dataset: bytes, resume: bytes | None = None, stop_after: int | None = None) -> None:
        self.dataset, self.resume, self.stop_after = dataset, resume, stop_after
        self.checkpoints: list[bytes] = []
        self.output: bytes | None = None
        self.outputs: dict[str, bytes] = {}
        self.models: dict[str, bytes] = {}
        self.excluded: np.ndarray | None = None
        self.classification: SimpleNamespace | None = None

    def read_input(self, key: str, checksum: str, max_bytes: int, prefix: str = "datasets") -> bytes:
        blob = self.models.get(key, self.dataset)
        assert hashlib.sha256(blob).hexdigest() == checksum
        return blob

    def read_dataset(self, ref: dict[str, object]) -> SimpleNamespace:
        t = load(self.dataset)
        x, y = t["X"], t["y"]
        keep = np.ones(len(x), dtype=bool) if self.excluded is None else ~np.isin(np.arange(len(x)), self.excluded)
        pos = np.flatnonzero(keep)
        return SimpleNamespace(x=x[pos], y=y[pos], pos=pos, n_original=len(x))

    def resume_state(self) -> bytes | None:
        return self.resume

    def check(self) -> None:
        return None

    def checkpoint(self, name: str, data: bytes) -> None:
        self.checkpoints.append(data)
        if self.stop_after is not None and len(self.checkpoints) == self.stop_after:
            raise _Stop

    def sleep_ms(self, ms: int) -> None:
        return None

    def write_output(self, kind: str, data: bytes) -> dict[str, object]:
        assert kind in ("model", "exclusion_list")
        self.outputs[kind] = data
        if kind == "model":
            self.output = data
        return {"slot_id": "s", "checksum": hashlib.sha256(data).hexdigest(), "size_bytes": len(data)}


def _spec(data: bytes, shards: int = 4) -> dict[str, object]:
    return {
        "params": {"seed": 3, "max_iter": 100, "shards": shards},
        "dataset": {"key": "datasets/x", "checksum": hashlib.sha256(data).hexdigest()},
    }


def _dataset_bytes() -> bytes:
    x, y = _blobs()
    return save({"X": x, "y": y})


def test_resume_after_interruption_is_bit_identical_to_a_full_run() -> None:
    data = _dataset_bytes()
    full = FakeCtx(data)
    Sisa().execute(_spec(data), full)

    first = FakeCtx(data, stop_after=2)
    with pytest.raises(_Stop):
        Sisa().execute(_spec(data), first)
    resumed = FakeCtx(data, resume=first.checkpoints[-1])
    out = Sisa().execute(_spec(data), resumed)

    assert resumed.output == full.output
    assert out["metrics"]["shards_resumed"] == 2.0
    assert out["metrics"]["train_accuracy"] > 0.9


def test_checkpoint_for_a_different_job_is_rejected() -> None:
    data = _dataset_bytes()
    first = FakeCtx(data, stop_after=1)
    with pytest.raises(_Stop):
        Sisa().execute(_spec(data), first)
    with pytest.raises(StrategyInputError):
        Sisa().execute(
            _spec(data, shards=3),
            FakeCtx(
                data,
                resume=save(
                    {
                        "coef": np.zeros((9, 1, 4), np.float32),
                        "intercept": np.zeros((9, 1), np.float32),
                        "classes": np.array([0, 1], np.int64),
                    }
                ),
            ),
        )


def test_unlearn_retrains_only_affected_shards_and_matches_fresh_retrain() -> None:
    x, y = _blobs()
    k, seed = 4, 3
    classes = np.unique(y)
    shards = shard_indices(len(x), k, seed)
    cs, bs = zip(
        *[fit_shard(x, y, s, seed=seed + i, max_iter=100, classes=classes) for i, s in enumerate(shards)], strict=True
    )
    mask = np.zeros(len(x), dtype=bool)
    mask[shards[1][:5]] = True
    nc, nb, affected = unlearn(
        x, y, mask, k=k, seed=seed, max_iter=100, coefs=list(cs), intercepts=list(bs), classes=classes
    )
    assert affected == [1]
    for i in (0, 2, 3):
        assert np.array_equal(nc[i], cs[i]) and np.array_equal(nb[i], bs[i])  # untouched shards are bit-identical
    keep = shards[1][~mask[shards[1]]]
    fc, fb = fit_shard(x, y, keep, seed=seed + 1, max_iter=100, classes=classes)
    assert np.array_equal(nc[1], fc) and np.array_equal(nb[1], fb)  # exact: equals retrain without the rows
    assert np.array_equal(pack_state(nc, nb, classes), pack_state(nc, nb, classes))


def test_forget_accuracy_drops_while_retain_accuracy_stays_high() -> None:
    r = np.random.default_rng(11)
    n, f, k, seed = 160, 200, 2, 5  # many features, random labels: the shard model memorizes its rows
    x = r.normal(size=(n, f)).astype(np.float32)
    y = r.integers(0, 2, n).astype(np.int64)
    classes = np.unique(y)
    shards = shard_indices(n, k, seed)
    cs, bs = zip(
        *[fit_shard(x, y, s, seed=seed + i, max_iter=500, classes=classes) for i, s in enumerate(shards)], strict=True
    )
    forget = shards[0][:20]
    mask = np.zeros(n, dtype=bool)
    mask[forget] = True
    before = float(np.mean(predict([cs[0]], [bs[0]], classes, x[forget]) == y[forget]))
    nc, nb, _ = unlearn(x, y, mask, k=k, seed=seed, max_iter=500, coefs=list(cs), intercepts=list(bs), classes=classes)
    after = float(np.mean(predict([nc[0]], [nb[0]], classes, x[forget]) == y[forget]))
    assert before > 0.9 and after < 0.8, (before, after)
    retain = shards[1]  # the untouched shard still fits its own data
    assert float(np.mean(predict([nc[1]], [nb[1]], classes, x[retain]) == y[retain])) > 0.9


def test_single_class_shard_is_rejected() -> None:
    x, y = _blobs()
    with pytest.raises(StrategyInputError):
        fit_shard(x, y, np.where(y == 0)[0], seed=1, max_iter=10, classes=np.unique(y))


def test_dataset_parser_rejects_wrong_shapes() -> None:
    with pytest.raises(StrategyInputError):
        load_dataset(save({"X": np.zeros((4, 2), np.float64), "y": np.zeros(4, np.int64)}))
    with pytest.raises(StrategyInputError):
        load_dataset(b"not safetensors")


def test_manifest_matches_the_server_contract() -> None:
    m = Sisa().describe()
    assert set(m) == {
        "name",
        "version",
        "api_version",
        "min_hardware",
        "exact_unlearning",
        "supported_metrics",
        "max_state_bytes",
        "max_runtime_ms",
        "job_spec_schema",
        "manifest_schema_version",
        "compatible_templates",
        "compatible_training_modes",
        "max_parameter_count",
        "parameter_schema",
    }
    assert m["manifest_schema_version"] == "v2" and m["compatible_training_modes"] == ["sisa"]
    assert m["exact_unlearning"] is True and m["min_hardware"] == "cpu"
    assert load(save({"a": np.zeros(1, np.float32)}))  # safetensors available in this env


def _unlearn_fixture(forget: list[int]) -> tuple[bytes, FakeCtx, dict[str, object], bytes]:
    data = _dataset_bytes()
    train_ctx = FakeCtx(data)
    Sisa().execute(_spec(data), train_ctx)
    base = train_ctx.output
    assert base is not None
    ctx = FakeCtx(data)
    ctx.models["models/base"] = base
    ctx.classification = SimpleNamespace(
        forgotten_pos=np.array(sorted(forget), dtype=np.int64),
        forgotten=len(forget),
        exclusion_json=lambda: json.dumps({"version": 1, "ids": [str(i) for i in sorted(forget)]}).encode(),
    )
    spec = {
        "kind": "unlearn",
        "dataset": {"key": "datasets/x", "checksum": hashlib.sha256(data).hexdigest()},
        "base_model": {"key": "models/base", "checksum": hashlib.sha256(base).hexdigest()},
    }
    return data, ctx, spec, base


def test_trained_model_carries_the_metadata_unlearning_needs() -> None:
    from lethe_sisa.strategy import read_metadata

    _, _, _, base = _unlearn_fixture([0])
    assert read_metadata(base) == {"seed": "3", "max_iter": "100", "n_original": "120"}


def test_repair_unlearn_is_exact_and_leaves_unaffected_shards_bit_identical() -> None:
    from lethe_sisa.strategy import shard_of

    forget = [3, 50]
    data, ctx, spec, base = _unlearn_fixture(forget)
    out = Sisa().execute(spec, ctx)
    assert out["path_taken"] == "sisa_unlearn"
    assert set(ctx.outputs) == {"model", "exclusion_list"}
    so = shard_of(120, 4, 3)
    affected = sorted({int(so[i]) for i in forget})
    assert out["metrics"]["affected_shards"] == float(len(affected))
    old, new = load(base), load(ctx.outputs["model"])
    for i in range(4):
        same = np.array_equal(old["coef"][i], new["coef"][i])
        assert same == (i not in affected)
    # exactness: affected shards equal a fresh retrain on exclusion-filtered data
    t = load(data)
    keep = np.ones(120, dtype=bool)
    keep[forget] = False
    for i in affected:
        idx = np.flatnonzero((so == i) & keep)
        c, b = fit_shard(t["X"], t["y"], idx, seed=3 + i, max_iter=100, classes=np.unique(t["y"]))
        assert np.array_equal(new["coef"][i], c) and np.array_equal(new["intercept"][i], b)


def test_repair_unlearn_second_round_only_touches_new_shards() -> None:
    data, ctx, spec, base = _unlearn_fixture([3])
    Sisa().execute(spec, ctx)
    ctx2 = FakeCtx(data)
    ctx2.excluded = np.array([3])
    ctx2.models["models/base"] = ctx.outputs["model"]
    ctx2.classification = SimpleNamespace(forgotten_pos=np.array([77]), forgotten=1, exclusion_json=lambda: b"{}")
    spec2 = {**spec, "base_model": {"key": "models/base", "checksum": hashlib.sha256(ctx.outputs["model"]).hexdigest()}}
    out = Sisa().execute(spec2, ctx2)
    assert out["metrics"]["affected_shards"] == 1.0


def test_mlp_sisa_train_and_unlearn_preserve_unaffected_shards() -> None:
    data = _dataset_bytes()
    train_ctx = FakeCtx(data)
    spec = {
        **_spec(data),
        "template": {"name": "mlp_small", "version": "1"},
        "parameters": {"epochs": 3, "batch_size": 32, "learning_rate": 0.03, "l2": 0.0001, "hidden_units": 8},
    }
    Sisa().execute(spec, train_ctx)
    assert train_ctx.output is not None
    old = load(train_ctx.output)
    assert old["w1"].shape == (4, 4, 8)
    ctx = FakeCtx(data)
    ctx.models["models/base"] = train_ctx.output
    ctx.classification = SimpleNamespace(
        forgotten_pos=np.array([3], dtype=np.int64), forgotten=1, exclusion_json=lambda: b"{}"
    )
    out = Sisa().execute(
        {
            "kind": "unlearn",
            "dataset": {"key": "datasets/x", "checksum": hashlib.sha256(data).hexdigest()},
            "base_model": {"key": "models/base", "checksum": hashlib.sha256(train_ctx.output).hexdigest()},
        },
        ctx,
    )
    assert out["path_taken"] == "sisa_unlearn"
    new = load(ctx.outputs["model"])
    from lethe_sisa.strategy import shard_of

    affected = int(shard_of(120, 4, 3)[3])
    for shard in range(4):
        assert np.array_equal(old["w1"][shard], new["w1"][shard]) == (shard != affected)


def test_repair_unlearn_rejects_models_without_metadata() -> None:
    data = _dataset_bytes()
    x, y = _blobs()
    c, b = fit_shard(x, y, np.r_[0:30, 60:90], seed=0, max_iter=50, classes=np.unique(y))
    bare = pack_state([c, c], [b, b], np.unique(y))  # no metadata (a Phase 1 model)
    ctx = FakeCtx(data)
    ctx.models["models/base"] = bare
    ctx.classification = SimpleNamespace(forgotten_pos=np.array([1]), forgotten=1, exclusion_json=lambda: b"{}")
    spec = {
        "kind": "unlearn",
        "dataset": {"key": "d", "checksum": hashlib.sha256(data).hexdigest()},
        "base_model": {"key": "models/base", "checksum": hashlib.sha256(bare).hexdigest()},
    }
    with pytest.raises(StrategyInputError):
        Sisa().execute(spec, ctx)


def test_plan_proposes_the_exact_path_for_unlearn() -> None:
    p = Sisa().plan({"kind": "unlearn"}, None)
    assert p["path_taken"] == "sisa_unlearn" and [a["kind"] for a in p["artifacts"]] == ["model", "exclusion_list"]
