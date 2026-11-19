"""SISA numerics and resume behavior on tiny synthetic data generated at test time (SEC-DATA-12)."""

from __future__ import annotations

import hashlib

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

    def read_input(self, key: str, checksum: str, max_bytes: int) -> bytes:  # noqa: ARG002
        assert hashlib.sha256(self.dataset).hexdigest() == checksum
        return self.dataset

    def resume_state(self) -> bytes | None:
        return self.resume

    def check(self) -> None:
        return None

    def checkpoint(self, name: str, data: bytes) -> None:  # noqa: ARG002
        self.checkpoints.append(data)
        if self.stop_after is not None and len(self.checkpoints) == self.stop_after:
            raise _Stop

    def sleep_ms(self, ms: int) -> None:  # noqa: ARG002
        return None

    def write_output(self, kind: str, data: bytes) -> dict[str, object]:
        assert kind == "model"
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
        Sisa().execute(_spec(data, shards=3), FakeCtx(data, resume=save({"coef": np.zeros((9, 1, 4), np.float32),
                                                                         "intercept": np.zeros((9, 1), np.float32),
                                                                         "classes": np.array([0, 1], np.int64)})))


def test_unlearn_retrains_only_affected_shards_and_matches_fresh_retrain() -> None:
    x, y = _blobs()
    k, seed = 4, 3
    classes = np.unique(y)
    shards = shard_indices(len(x), k, seed)
    cs, bs = zip(*[fit_shard(x, y, s, seed=seed + i, max_iter=100, classes=classes) for i, s in enumerate(shards)],
                 strict=True)
    mask = np.zeros(len(x), dtype=bool)
    mask[shards[1][:5]] = True
    nc, nb, affected = unlearn(x, y, mask, k=k, seed=seed, max_iter=100, coefs=list(cs), intercepts=list(bs),
                               classes=classes)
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
    cs, bs = zip(*[fit_shard(x, y, s, seed=seed + i, max_iter=500, classes=classes) for i, s in enumerate(shards)],
                 strict=True)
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
    assert set(m) == {"name", "version", "api_version", "min_hardware", "exact_unlearning", "supported_metrics",
                      "max_state_bytes", "max_runtime_ms", "job_spec_schema"}
    assert m["exact_unlearning"] is True and m["min_hardware"] == "cpu"
    assert load(save({"a": np.zeros(1, np.float32)}))  # safetensors available in this env
