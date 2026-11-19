"""SISA: Sharded, Isolated, Sliced, Aggregated training.

Exactness (lethe.md §7.5): forgetting retrains every shard containing a forgotten sample from scratch on
exclusion-filtered data; unaffected shards stay bit-identical. Phase 1 ships sharded training with per-shard
checkpoints (resume after a crash) and the exact `unlearn` primitive; Phase 2 wires it into repair jobs.
"""

from __future__ import annotations

import json
from importlib import resources
from typing import Any

import numpy as np
from safetensors.numpy import load, save
from sklearn.linear_model import LogisticRegression

MAX_ROWS = 1_000_000
MAX_COLS = 1024
MAX_SHARDS = 16
MAX_INPUT_BYTES = 256 << 20


class StrategyInputError(ValueError):
    """Untrusted input is outside the contract; the worker reports `invalid_result` (non-retryable)."""


def load_dataset(data: bytes) -> tuple[np.ndarray, np.ndarray]:
    """Parse after the checksum was verified by ctx; reject anything outside the declared shape/dtype."""
    try:
        t = load(data)
    except Exception as e:  # noqa: BLE001 - parser errors are untrusted-input failures
        raise StrategyInputError("dataset is not valid safetensors") from e
    if set(t) != {"X", "y"}:
        raise StrategyInputError("dataset needs tensors X and y")
    x, y = t["X"], t["y"]
    if x.dtype != np.float32 or y.dtype not in (np.int64, np.int32) or x.ndim != 2 or y.ndim != 1 or len(x) != len(y):
        raise StrategyInputError("dataset tensors have wrong dtype or shape")
    if not (2 <= len(x) <= MAX_ROWS) or not (1 <= x.shape[1] <= MAX_COLS) or not np.isfinite(x).all():
        raise StrategyInputError("dataset out of bounds")
    if len(np.unique(y)) < 2:
        raise StrategyInputError("dataset needs at least two classes")
    return x, y.astype(np.int64)


def shard_indices(n: int, k: int, seed: int) -> list[np.ndarray]:
    """Deterministic shard assignment over the ORIGINAL row order, so exclusion never reshuffles shards."""
    if not 2 <= k <= MAX_SHARDS or k > n:
        raise StrategyInputError("invalid shard count")
    perm = np.random.default_rng(seed).permutation(n)
    return [np.sort(perm[i::k]) for i in range(k)]


def fit_shard(
    x: np.ndarray, y: np.ndarray, idx: np.ndarray, *, seed: int, max_iter: int, classes: np.ndarray
) -> tuple[np.ndarray, np.ndarray]:
    """Train one shard model; float32 immediately so resumed and fresh runs are bit-identical."""
    ys = y[idx]
    if not np.array_equal(np.unique(ys), classes):
        raise StrategyInputError("every shard must contain every class")
    clf = LogisticRegression(max_iter=max_iter, random_state=seed)
    clf.fit(x[idx], ys)
    return (
        np.ascontiguousarray(clf.coef_, dtype=np.float32),
        np.ascontiguousarray(clf.intercept_, dtype=np.float32),
    )


def pack_state(coefs: list[np.ndarray], intercepts: list[np.ndarray], classes: np.ndarray) -> bytes:
    return save(
        {
            "coef": np.ascontiguousarray(np.stack(coefs), dtype=np.float32),
            "intercept": np.ascontiguousarray(np.stack(intercepts), dtype=np.float32),
            "classes": np.ascontiguousarray(classes, dtype=np.int64),
        }
    )


def unpack_state(
    data: bytes, k: int, classes: np.ndarray, n_features: int
) -> tuple[list[np.ndarray], list[np.ndarray]]:
    """Parse a checkpoint (checksum already verified); bounds-check everything before use."""
    try:
        t = load(data)
    except Exception as e:  # noqa: BLE001
        raise StrategyInputError("checkpoint is not valid safetensors") from e
    if set(t) != {"coef", "intercept", "classes"}:
        raise StrategyInputError("checkpoint tensors invalid")
    coef, icpt, cls = t["coef"], t["intercept"], t["classes"]
    rows = 1 if len(classes) == 2 else len(classes)
    done = coef.shape[0] if coef.ndim == 3 else -1
    if (
        not (1 <= done <= k)
        or coef.shape[1:] != (rows, n_features)
        or icpt.shape != (done, rows)
        or not np.array_equal(cls, classes)
        or coef.dtype != np.float32
        or icpt.dtype != np.float32
        or not np.isfinite(coef).all()
        or not np.isfinite(icpt).all()
    ):
        raise StrategyInputError("checkpoint does not match this job")
    return [coef[i] for i in range(done)], [icpt[i] for i in range(done)]


def predict(coefs: list[np.ndarray], intercepts: list[np.ndarray], classes: np.ndarray, x: np.ndarray) -> np.ndarray:
    """Aggregate: average the per-shard decision scores."""
    scores = np.mean([x @ c.T + b for c, b in zip(coefs, intercepts, strict=True)], axis=0)
    if scores.shape[1] == 1:
        return classes[(scores[:, 0] > 0).astype(np.int64)]
    return classes[np.argmax(scores, axis=1)]


def unlearn(
    x: np.ndarray,
    y: np.ndarray,
    forget_mask: np.ndarray,
    *,
    k: int,
    seed: int,
    max_iter: int,
    coefs: list[np.ndarray],
    intercepts: list[np.ndarray],
    classes: np.ndarray,
) -> tuple[list[np.ndarray], list[np.ndarray], list[int]]:
    """Exact SISA unlearning: retrain only shards containing forgotten rows, from scratch, on filtered data."""
    shards = shard_indices(len(x), k, seed)
    new_c, new_b = list(coefs), list(intercepts)
    affected = [i for i, idx in enumerate(shards) if bool(forget_mask[idx].any())]
    for i in affected:
        keep = shards[i][~forget_mask[shards[i]]]
        new_c[i], new_b[i] = fit_shard(x, y, keep, seed=seed + i, max_iter=max_iter, classes=classes)
    return new_c, new_b, affected


class Sisa:
    """Strategy contract: describe / plan / execute (lethe.md §7.1). Uses only the `ctx` handle."""

    def describe(self) -> dict[str, Any]:
        raw = resources.files("lethe_sisa").joinpath("manifest.json").read_text(encoding="utf-8")
        meta: dict[str, Any] = json.loads(raw)
        return meta

    def plan(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:  # noqa: ARG002
        return {"path_taken": "sisa_train", "artifacts": [{"kind": "model"}]}

    def execute(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        params, ds = spec["params"], spec["dataset"]
        k, seed, max_iter = int(params["shards"]), int(params["seed"]), int(params["max_iter"])
        delay_ms = int(params.get("shard_delay_ms", 0))
        x, y = load_dataset(ctx.read_input(ds["key"], ds["checksum"], MAX_INPUT_BYTES))
        classes = np.unique(y)
        shards = shard_indices(len(x), k, seed)
        coefs: list[np.ndarray] = []
        intercepts: list[np.ndarray] = []
        prev: bytes | None = ctx.resume_state()
        if prev is not None:
            coefs, intercepts = unpack_state(prev, k, classes, x.shape[1])
        resumed = len(coefs)
        for i in range(resumed, k):
            ctx.check()
            c, b = fit_shard(x, y, shards[i], seed=seed + i, max_iter=max_iter, classes=classes)
            coefs.append(c)
            intercepts.append(b)
            ctx.checkpoint(f"shard{i}.safetensors", pack_state(coefs, intercepts, classes))
            if delay_ms:
                ctx.sleep_ms(delay_ms)
        art = ctx.write_output("model", pack_state(coefs, intercepts, classes))
        acc = float(np.mean(predict(coefs, intercepts, classes, x) == y))
        return {
            "path_taken": "sisa_train",
            "artifacts": [art],
            "metrics": {
                "train_accuracy": acc,
                "n_samples": float(len(x)),
                "n_features": float(x.shape[1]),
                "shards": float(k),
                "shards_resumed": float(resumed),
            },
        }
