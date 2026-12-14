"""SISA: Sharded, Isolated, Sliced, Aggregated training.

Exactness (lethe.md §7.5): forgetting retrains every shard containing a forgotten sample from scratch on
exclusion-filtered data; unaffected shards stay bit-identical. Phase 1 ships sharded training with per-shard
checkpoints (resume after a crash) and the exact `unlearn` primitive. Phase 2 (1.1.1) wires it into repair jobs:
kept rows come from ctx.read_dataset
(DataReader, exclusion always applied) with their ORIGINAL positions, so shard membership never changes.
"""

from __future__ import annotations

import json
from importlib import resources
from typing import Any, cast

import numpy as np
from lethe_sisa.serialization import bounded_load as load
from lethe_sisa.serialization import canonical_save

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
    except Exception as e:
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
    del seed  # zero initialization and fixed row order are deterministic
    xb = np.asarray(x[idx], dtype=np.float64)
    epochs = min(max_iter, 50)
    if len(classes) == 2:
        w = np.zeros((1, x.shape[1]), dtype=np.float64)
        b = np.zeros(1, dtype=np.float64)
        target = (ys == classes[1]).astype(np.float64)
        for _ in range(epochs):
            score = np.clip(xb @ w[0] + b[0], -60.0, 60.0)
            delta = 1.0 / (1.0 + np.exp(-score)) - target
            w[0] -= 0.1 * (delta @ xb / len(xb) + 0.0001 * w[0])
            b[0] -= 0.1 * delta.mean()
    else:
        w = np.zeros((len(classes), x.shape[1]), dtype=np.float64)
        b = np.zeros(len(classes), dtype=np.float64)
        target = np.searchsorted(classes, ys)
        for _ in range(epochs):
            scores = xb @ w.T + b
            exp = np.exp(np.clip(scores - scores.max(axis=1, keepdims=True), -60.0, 0.0))
            delta = exp / exp.sum(axis=1, keepdims=True)
            delta[np.arange(len(xb)), target] -= 1.0
            w -= 0.1 * (delta.T @ xb / len(xb) + 0.0001 * w)
            b -= 0.1 * delta.mean(axis=0)
    return np.ascontiguousarray(w, dtype=np.float32), np.ascontiguousarray(b, dtype=np.float32)


def pack_state(
    coefs: list[np.ndarray], intercepts: list[np.ndarray], classes: np.ndarray, meta: dict[str, str] | None = None
) -> bytes:
    data = canonical_save(
        {
            "coef": np.ascontiguousarray(np.stack(coefs), dtype=np.float32),
            "intercept": np.ascontiguousarray(np.stack(intercepts), dtype=np.float32),
            "classes": np.ascontiguousarray(classes, dtype=np.int64),
        },
        metadata=meta,
    )
    header_size = int.from_bytes(data[:8], "little")
    header: object = json.loads(data[8 : 8 + header_size])
    if not isinstance(header, dict):
        raise StrategyInputError("model header invalid")
    encoded = json.dumps(header, sort_keys=True, separators=(",", ":")).encode()
    padded_size = (len(encoded) + 7) & ~7
    return padded_size.to_bytes(8, "little") + encoded.ljust(padded_size, b" ") + data[8 + header_size :]


def read_metadata(data: bytes) -> dict[str, str]:
    """Bounded parse of the safetensors header metadata (seed, max_iter, n_original travel with the model)."""
    if len(data) < 8:
        raise StrategyInputError("model too short")
    n = int.from_bytes(data[:8], "little")
    if n > 1 << 20 or 8 + n > len(data):
        raise StrategyInputError("model header invalid")
    try:
        header: object = json.loads(data[8 : 8 + n])
    except ValueError as e:
        raise StrategyInputError("model header invalid") from e
    if not isinstance(header, dict):
        raise StrategyInputError("model header invalid")
    md: object = cast(dict[object, object], header).get("__metadata__", {})
    if not isinstance(md, dict):
        raise StrategyInputError("model metadata invalid")
    metadata = cast(dict[object, object], md)
    if not all(isinstance(k, str) and isinstance(v, str) for k, v in metadata.items()):
        raise StrategyInputError("model metadata invalid")
    return cast(dict[str, str], metadata)


def shard_of(n: int, k: int, seed: int) -> np.ndarray:
    """Shard id of every ORIGINAL row position."""
    out = np.empty(n, dtype=np.int64)
    for i, idx in enumerate(shard_indices(n, k, seed)):
        out[idx] = i
    return out


def unpack_state(
    data: bytes, k: int, classes: np.ndarray, n_features: int
) -> tuple[list[np.ndarray], list[np.ndarray]]:
    """Parse a checkpoint (checksum already verified); bounds-check everything before use."""
    try:
        t = load(data)
    except Exception as e:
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


def fit_mlp_shard(
    x: np.ndarray,
    y: np.ndarray,
    idx: np.ndarray,
    *,
    seed: int,
    epochs: int,
    batch_size: int,
    learning_rate: float,
    l2: float,
    hidden_units: int,
    classes: np.ndarray,
) -> dict[str, np.ndarray]:
    ys, xb = y[idx], np.asarray(x[idx], dtype=np.float64)
    if not np.array_equal(np.unique(ys), classes):
        raise StrategyInputError("every shard must contain every class")
    rng = np.random.default_rng(seed)
    w1 = rng.normal(0.0, np.sqrt(2.0 / x.shape[1]), (x.shape[1], hidden_units))
    b1 = np.zeros(hidden_units, dtype=np.float64)
    w2 = rng.normal(0.0, np.sqrt(2.0 / hidden_units), (hidden_units, len(classes)))
    b2 = np.zeros(len(classes), dtype=np.float64)
    target = np.searchsorted(classes, ys)
    for _ in range(min(epochs, 50)):
        for start in range(0, len(idx), batch_size):
            batch = np.arange(start, min(start + batch_size, len(idx)))
            z1 = xb[batch] @ w1 + b1
            hidden = np.maximum(z1, 0.0)
            scores = hidden @ w2 + b2
            exp = np.exp(np.clip(scores - scores.max(axis=1, keepdims=True), -60.0, 0.0))
            delta2 = exp / exp.sum(axis=1, keepdims=True)
            delta2[np.arange(len(batch)), target[batch]] -= 1.0
            delta2 /= len(batch)
            grad_w2, grad_b2 = hidden.T @ delta2 + l2 * w2, delta2.sum(axis=0)
            delta1 = (delta2 @ w2.T) * (z1 > 0.0)
            w1 -= learning_rate * (xb[batch].T @ delta1 + l2 * w1)
            b1 -= learning_rate * delta1.sum(axis=0)
            w2 -= learning_rate * grad_w2
            b2 -= learning_rate * grad_b2
    return {
        name: np.ascontiguousarray(value, dtype=np.float32)
        for name, value in {"w1": w1, "b1": b1, "w2": w2, "b2": b2}.items()
    }


def pack_mlp(models: list[dict[str, np.ndarray]], classes: np.ndarray, meta: dict[str, str]) -> bytes:
    tensors = {name: np.stack([model[name] for model in models]) for name in ("w1", "b1", "w2", "b2")}
    tensors["classes"] = np.ascontiguousarray(classes, dtype=np.int64)
    return canonical_save({name: np.ascontiguousarray(value) for name, value in tensors.items()}, metadata=meta)


def predict_mlp(models: list[dict[str, np.ndarray]], classes: np.ndarray, x: np.ndarray) -> np.ndarray:
    probabilities = []
    for model in models:
        hidden = np.maximum(x @ model["w1"] + model["b1"], 0.0)
        scores = hidden @ model["w2"] + model["b2"]
        exp = np.exp(np.clip(scores - scores.max(axis=1, keepdims=True), -60.0, 0.0))
        probabilities.append(exp / exp.sum(axis=1, keepdims=True))
    return classes[np.argmax(np.mean(probabilities, axis=0), axis=1)]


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

    def plan(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        if spec.get("kind") == "unlearn":
            return {"path_taken": "sisa_unlearn", "artifacts": [{"kind": "model"}, {"kind": "exclusion_list"}]}
        return {"path_taken": "sisa_train", "artifacts": [{"kind": "model"}]}

    def execute(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        if spec.get("kind") == "unlearn":
            return self._unlearn(spec, ctx)
        params, ds = spec["params"], spec["dataset"]
        k, seed, max_iter = int(params["shards"]), int(params["seed"]), int(params["max_iter"])
        delay_ms = int(params.get("shard_delay_ms", 0))
        rows = ctx.read_dataset(ds)  # DataReader: kept rows + original positions
        x, y = rows.x, rows.y
        so = shard_of(rows.n_original, k, seed)
        local = [np.flatnonzero(so[rows.pos] == i) for i in range(k)]
        classes = np.unique(y)
        template = str(spec.get("template", {}).get("name", "logreg_softmax"))
        parameters = spec.get("parameters", {})
        meta = {"seed": str(seed), "max_iter": str(max_iter), "n_original": str(rows.n_original)}
        if "template" in spec:
            meta.update(
                {"template": template, "parameters": json.dumps(parameters, sort_keys=True, separators=(",", ":"))}
            )
        if template == "mlp_small":
            models: list[dict[str, np.ndarray]] = []
            for i in range(k):
                ctx.check()
                models.append(
                    fit_mlp_shard(
                        x,
                        y,
                        local[i],
                        seed=seed + i,
                        epochs=int(parameters.get("epochs", max_iter)),
                        batch_size=int(parameters.get("batch_size", 128)),
                        learning_rate=float(parameters.get("learning_rate", 0.05)),
                        l2=float(parameters.get("l2", 0.0001)),
                        hidden_units=int(parameters.get("hidden_units", 32)),
                        classes=classes,
                    )
                )
                ctx.checkpoint(f"shard{i}.safetensors", pack_mlp(models, classes, meta))
                if delay_ms:
                    ctx.sleep_ms(delay_ms)
            art = ctx.write_output("model", pack_mlp(models, classes, meta))
            acc = float(np.mean(predict_mlp(models, classes, x) == y))
            return {
                "path_taken": "sisa_train",
                "artifacts": [art],
                "metrics": {
                    "train_accuracy": acc,
                    "n_samples": float(len(x)),
                    "n_features": float(x.shape[1]),
                    "shards": float(k),
                    "shards_resumed": 0.0,
                },
            }
        if template != "logreg_softmax":
            raise StrategyInputError("template is not installed")
        coefs: list[np.ndarray] = []
        intercepts: list[np.ndarray] = []
        prev: bytes | None = ctx.resume_state()
        if prev is not None:
            coefs, intercepts = unpack_state(prev, k, classes, x.shape[1])
        resumed = len(coefs)
        for i in range(resumed, k):
            ctx.check()
            c, b = fit_shard(x, y, local[i], seed=seed + i, max_iter=max_iter, classes=classes)
            coefs.append(c)
            intercepts.append(b)
            ctx.checkpoint(f"shard{i}.safetensors", pack_state(coefs, intercepts, classes))
            if delay_ms:
                ctx.sleep_ms(delay_ms)
        art = ctx.write_output("model", pack_state(coefs, intercepts, classes, meta))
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

    def _unlearn(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        """Exact path: retrain, from scratch on filtered data, only shards that contain a NEWLY forgotten row."""
        cls = ctx.classification
        if cls is None:
            raise StrategyInputError("unlearn requires the platform classification")
        ref = spec["base_model"]
        base = ctx.read_input(ref["key"], ref["checksum"], MAX_INPUT_BYTES, "models")
        try:
            meta = read_metadata(base)
            seed, max_iter, n0 = int(meta["seed"]), int(meta["max_iter"]), int(meta["n_original"])
            t = load(base)
        except (KeyError, ValueError) as e:
            raise StrategyInputError("base model lacks SISA metadata (train it with strategy 1.1.1)") from e
        template = meta.get("template", "logreg_softmax")
        if template == "mlp_small":
            required = {"w1", "b1", "w2", "b2", "classes"}
            if set(t) != required or t["w1"].ndim != 3:
                raise StrategyInputError("base model tensors invalid")
            classes, k = t["classes"], t["w1"].shape[0]
            rows = ctx.read_dataset(spec["dataset"])
            if rows.n_original != n0:
                raise StrategyInputError("dataset does not match the model's training data")
            keep = ~np.isin(rows.pos, cls.forgotten_pos)
            so = shard_of(n0, k, seed)
            affected = sorted({int(v) for v in so[cls.forgotten_pos]})
            models = [{name: t[name][i].copy() for name in ("w1", "b1", "w2", "b2")} for i in range(k)]
            parameters = json.loads(meta.get("parameters", "{}"))
            for i in affected:
                idx = np.flatnonzero((so[rows.pos] == i) & keep)
                models[i] = fit_mlp_shard(
                    rows.x,
                    rows.y,
                    idx,
                    seed=seed + i,
                    epochs=int(parameters.get("epochs", max_iter)),
                    batch_size=int(parameters.get("batch_size", 128)),
                    learning_rate=float(parameters.get("learning_rate", 0.05)),
                    l2=float(parameters.get("l2", 0.0001)),
                    hidden_units=int(parameters.get("hidden_units", 32)),
                    classes=classes,
                )
            identical = all(
                all(np.array_equal(models[i][name], t[name][i]) for name in ("w1", "b1", "w2", "b2"))
                for i in range(k)
                if i not in affected
            )
            if not identical:
                raise StrategyInputError("unaffected shard changed")
            model = ctx.write_output("model", pack_mlp(models, classes, meta))
            excl = ctx.write_output("exclusion_list", cls.exclusion_json())
            acc = float(np.mean(predict_mlp(models, classes, rows.x[keep]) == rows.y[keep]))
            return {
                "path_taken": "sisa_unlearn",
                "artifacts": [model, excl],
                "metrics": {
                    "train_accuracy": acc,
                    "shards": float(k),
                    "affected_shards": float(len(affected)),
                    "unaffected_shards_identical": 1.0,
                    "forgotten": float(cls.forgotten),
                },
            }
        if (
            template != "logreg_softmax"
            or set(t) != {"coef", "intercept", "classes"}
            or t["coef"].ndim != 3
            or t["coef"].dtype != np.float32
        ):
            raise StrategyInputError("base model tensors invalid")
        coef, icpt, classes = t["coef"], t["intercept"], t["classes"]
        k = coef.shape[0]
        rows = ctx.read_dataset(spec["dataset"])  # excludes previously forgotten rows
        if rows.n_original != n0:
            raise StrategyInputError("dataset does not match the model's training data")
        keep = ~np.isin(rows.pos, cls.forgotten_pos)
        so = shard_of(n0, k, seed)
        affected = sorted({int(v) for v in so[cls.forgotten_pos]})
        coefs = [coef[i] for i in range(k)]
        intercepts = [icpt[i] for i in range(k)]
        for i in affected:
            ctx.check()
            idx = np.flatnonzero((so[rows.pos] == i) & keep)
            coefs[i], intercepts[i] = fit_shard(rows.x, rows.y, idx, seed=seed + i, max_iter=max_iter, classes=classes)
        identical = all(
            np.array_equal(coefs[i], coef[i]) and np.array_equal(intercepts[i], icpt[i])
            for i in range(k)
            if i not in affected
        )
        if not identical:
            raise StrategyInputError("unaffected shard changed")
        model = ctx.write_output("model", pack_state(coefs, intercepts, classes, meta))
        excl = ctx.write_output("exclusion_list", cls.exclusion_json())
        acc = float(np.mean(predict(coefs, intercepts, classes, rows.x[keep]) == rows.y[keep]))
        return {
            "path_taken": "sisa_unlearn",
            "artifacts": [model, excl],
            "metrics": {
                "train_accuracy": acc,
                "shards": float(k),
                "affected_shards": float(len(affected)),
                "unaffected_shards_identical": 1.0,
                "forgotten": float(cls.forgotten),
            },
        }
