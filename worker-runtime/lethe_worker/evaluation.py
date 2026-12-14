"""Platform-owned evaluation: forget accuracy, retain accuracy and a
loss-threshold membership-inference signal"""

from __future__ import annotations

import dataclasses

import numpy as np

from lethe_worker.datareader import Rows
from lethe_worker.errors import InvalidResultError
from lethe_worker.reference_cache import REFERENCE_CACHE
from lethe_worker.serialization import bounded_load as load
from lethe_worker.statistics import classification_statistics, classification_values, percentile_interval
from lethe_worker.templates import Params, probabilities, train

MAX_MIA_SAMPLES = 2000
MAX_REFERENCE_SEEDS = 5

# Mirror of contracts/enums.json `eval_metrics` (name → (min, max, integer)); a drift test keeps them identical. The
# control plane re-checks every value server-side and fails the job on any violation (lethe.md §10).
EVAL_METRIC_RANGES: dict[str, tuple[float, float, bool]] = {
    "forget_acc": (0.0, 1.0, False),
    "base_forget_acc": (0.0, 1.0, False),
    "retain_acc": (0.0, 1.0, False),
    "base_retain_acc": (0.0, 1.0, False),
    "mia_advantage": (0.0, 0.5, False),
    "base_mia_advantage": (0.0, 0.5, False),
    "forgotten_rows": (0.0, float(1 << 30), True),
    "retained_rows": (0.0, float(1 << 30), True),
}


def check_ranges(m: dict[str, float]) -> None:
    """Exactly the catalogued metrics, finite, in range and integral where declared; otherwise invalid_result."""
    if set(m) != set(EVAL_METRIC_RANGES):
        raise InvalidResultError("evaluation metrics do not match the contract")
    for name, (lo, hi, integer) in EVAL_METRIC_RANGES.items():
        v = m[name]
        if not np.isfinite(v) or v < lo or v > hi or (integer and v != float(int(v))):
            raise InvalidResultError("evaluation metric out of range")


class _Model:
    def __init__(self, data: bytes) -> None:
        try:
            t = load(data)
        except Exception as e:  # noqa: BLE001
            raise InvalidResultError("model is not valid safetensors") from e
        self._delegate: bytes | None = None
        if set(t) != {"coef", "intercept", "classes"}:
            # Single-model templates (MLP, Gaussian NB) are scored by template code; unknown layouts fail closed.
            cls = t.get("classes")
            if cls is None or cls.dtype != np.int64:
                raise InvalidResultError("model tensors invalid")
            self._delegate, self.classes = data, cls
            return
        coef, icpt, cls = t["coef"], t["intercept"], t["classes"]
        if coef.ndim == 2:  # platform train.v1 model: one shard
            coef, icpt = coef[None], icpt[None]
        if (
            coef.ndim != 3
            or icpt.shape != coef.shape[:2]
            or cls.dtype != np.int64
            or not (np.isfinite(coef).all() and np.isfinite(icpt).all())
        ):
            raise InvalidResultError("model tensors invalid")
        self.coef, self.icpt, self.classes = coef, icpt, cls

    def probs(self, x: np.ndarray) -> np.ndarray:
        if self._delegate is not None:
            return probabilities(self._delegate, x)
        if x.shape[1] != self.coef.shape[2]:
            raise InvalidResultError("model/dataset feature mismatch")
        s = np.mean([x @ c.T + b for c, b in zip(self.coef, self.icpt, strict=True)], axis=0)
        if s.shape[1] == 1:  # binary: logit of the positive class
            p = 1.0 / (1.0 + np.exp(-np.clip(s[:, 0], -60, 60)))
            return np.stack([1 - p, p], axis=1)
        e = np.exp(s - s.max(axis=1, keepdims=True))
        return e / e.sum(axis=1, keepdims=True)

    def _index(self, y: np.ndarray) -> np.ndarray:
        idx = np.searchsorted(self.classes, y)
        if (idx >= len(self.classes)).any() or not np.array_equal(
            self.classes[np.minimum(idx, len(self.classes) - 1)], y
        ):
            raise InvalidResultError("labels outside model classes")
        return idx

    def accuracy(self, rows: Rows) -> float:
        predicted = np.argmax(self.probs(rows.x), axis=1)
        expected = self._index(rows.y)
        return int(np.count_nonzero(predicted == expected)) / len(expected)

    def losses(self, rows: Rows) -> np.ndarray:
        p = self.probs(rows.x)[np.arange(len(rows.y)), self._index(rows.y)]
        return -np.log(np.clip(p, 1e-12, 1.0))


def mia_advantage(forgotten_loss: np.ndarray, retained_loss: np.ndarray) -> float:
    """Best single-threshold attack separating forgotten from retained losses: |balanced accuracy − 0.5| ∈ [0, 0.5]."""
    f, r = np.sort(forgotten_loss), np.sort(retained_loss)
    cand = np.concatenate([f, r, [np.inf]])
    tpr = 1.0 - np.searchsorted(f, cand, side="left") / len(f)  # forgotten predicted "forgotten" when loss >= t
    tnr = np.searchsorted(r, cand, side="left") / len(r)
    return float(np.max(np.abs((tpr + tnr) / 2.0 - 0.5)))


def evaluate(base: bytes, candidate: bytes, retained: Rows, forgotten: Rows, seed: int) -> dict[str, float]:
    b, c = _Model(base), _Model(candidate)
    rng = np.random.default_rng(seed)
    n = min(len(retained.y), MAX_MIA_SAMPLES)
    idx = np.sort(rng.permutation(len(retained.y))[:n])
    sample = Rows(retained.x[idx], retained.y[idx], retained.pos[idx], retained.n_original)
    m = {
        "forget_acc": c.accuracy(forgotten),
        "base_forget_acc": b.accuracy(forgotten),
        "retain_acc": c.accuracy(retained),
        "base_retain_acc": b.accuracy(retained),
        "mia_advantage": mia_advantage(c.losses(forgotten), c.losses(sample)),
        "base_mia_advantage": mia_advantage(b.losses(forgotten), b.losses(sample)),
        "forgotten_rows": float(len(forgotten.y)),
        "retained_rows": float(len(retained.y)),
    }
    check_ranges(m)
    return m


def baseline(
    model: bytes, sets: dict[str, Rows], *, seed: int, bootstrap_b: int, confidence: float
) -> dict[str, float]:
    """Frozen val/test evidence. Only aggregate point/CI/n values leave the worker."""
    result: dict[str, float] = {}
    for set_index, (set_name, rows) in enumerate(sorted(sets.items())):
        statistics = classification_statistics(probabilities(model, rows.x), rows.y)
        indices = np.arange(len(rows.y))
        for metric_index, (metric, statistic) in enumerate(sorted(statistics.items())):
            try:
                point, low, high, n = percentile_interval(
                    indices,
                    statistic,
                    seed=seed + set_index * 100 + metric_index,
                    samples=bootstrap_b,
                    confidence=confidence,
                )
            except ValueError:
                if metric == "roc_auc":  # undefined (e.g. one class present): omitted, never reported as a pass
                    continue
                raise
            prefix = f"base.{set_name}.{metric}"
            result.update({prefix: point, f"{prefix}.ci_low": low, f"{prefix}.ci_high": high, f"{prefix}.n": float(n)})
    return result


def _interval(
    result: dict[str, float], name: str, values: np.ndarray, *, seed: int, samples: int, confidence: float
) -> None:
    point, low, high, n = percentile_interval(
        values, lambda sample: float(np.mean(sample)), seed=seed, samples=samples, confidence=confidence
    )
    result.update({name: point, f"{name}.ci_low": low, f"{name}.ci_high": high, f"{name}.n": float(n)})


def _two_sample_interval(
    result: dict[str, float],
    name: str,
    left: np.ndarray,
    right: np.ndarray,
    *,
    seed: int,
    samples: int,
    confidence: float,
) -> None:
    rng = np.random.default_rng(seed)
    estimates = np.empty(samples, dtype=np.float64)
    for i in range(samples):
        estimates[i] = (
            left[rng.integers(0, len(left), len(left))].mean() - right[rng.integers(0, len(right), len(right))].mean()
        )
    lo, hi = np.quantile(estimates, [(1 - confidence) / 2, 1 - (1 - confidence) / 2])
    result.update(
        {
            name: float(left.mean() - right.mean()),
            f"{name}.ci_low": float(lo),
            f"{name}.ci_high": float(hi),
            f"{name}.n": float(min(len(left), len(right))),
        }
    )


def influence_precheck(
    model: bytes,
    forgotten: Rows,
    retained: Rows,
    holdout: Rows,
    *,
    seed: int,
    bootstrap_b: int,
    confidence: float,
    probe: tuple[list[int], list[float], int] | None = None,
    template: str | None = None,
    parameters: Params | None = None,
    reference_identity: tuple[str, str] | None = None,
    reference_rows: Rows | None = None,
) -> dict[str, float]:
    """Aggregate-only pre-check evidence; MIA remains explicitly a weak signal."""
    result: dict[str, float] = {}
    probabilities_by_set = {
        "forget": probabilities(model, forgotten.x),
        "retain": probabilities(model, retained.x),
        "holdout": probabilities(model, holdout.x),
    }
    losses: dict[str, np.ndarray] = {}
    accuracy: dict[str, np.ndarray] = {}
    for index, (name, rows) in enumerate((("forget", forgotten), ("retain", retained), ("holdout", holdout))):
        prob = probabilities_by_set[name]
        losses[name] = -np.log(np.clip(prob[np.arange(len(rows.y)), rows.y], 1e-12, 1.0))
        accuracy[name] = (np.argmax(prob, axis=1) == rows.y).astype(np.float64)
        _interval(
            result,
            f"base.{name}.accuracy",
            accuracy[name],
            seed=seed + index * 10,
            samples=bootstrap_b,
            confidence=confidence,
        )
        _interval(
            result,
            f"base.{name}.log_loss",
            losses[name],
            seed=seed + index * 10 + 1,
            samples=bootstrap_b,
            confidence=confidence,
        )
    rng = np.random.default_rng(seed + 100)
    loss_gap = np.empty(bootstrap_b, dtype=np.float64)
    acc_gap = np.empty(bootstrap_b, dtype=np.float64)
    for index in range(bootstrap_b):
        fi = rng.integers(0, len(forgotten.y), len(forgotten.y))
        hi = rng.integers(0, len(holdout.y), len(holdout.y))
        loss_gap[index] = float(losses["holdout"][hi].mean() - losses["forget"][fi].mean())
        acc_gap[index] = float(accuracy["forget"][fi].mean() - accuracy["holdout"][hi].mean())
    for name, values in (("influence.loss_gap", loss_gap), ("influence.acc_gap", acc_gap)):
        result.update(
            {
                name: float(values.mean()),
                f"{name}.ci_low": float(np.quantile(values, (1 - confidence) / 2)),
                f"{name}.ci_high": float(np.quantile(values, 1 - (1 - confidence) / 2)),
                f"{name}.n": float(min(len(forgotten.y), len(holdout.y))),
            }
        )
    threshold = float(np.median(losses["retain"]))
    forget_member = (losses["forget"] <= threshold).astype(np.float64)
    holdout_member = (losses["holdout"] <= threshold).astype(np.float64)
    _interval(
        result, "base.forget.member_rate", forget_member, seed=seed + 200, samples=bootstrap_b, confidence=confidence
    )
    _interval(
        result, "base.holdout.member_rate", holdout_member, seed=seed + 201, samples=bootstrap_b, confidence=confidence
    )
    _two_sample_interval(
        result,
        "influence.mia_advantage",
        forget_member,
        holdout_member,
        seed=seed + 202,
        samples=bootstrap_b,
        confidence=confidence,
    )
    reference: bytes | None = None
    if template is not None and parameters is not None:
        training_rows = reference_rows if reference_rows is not None else retained
        try:
            reference = REFERENCE_CACHE.get_or_train(
                template,
                training_rows.x,
                training_rows.y,
                parameters,
                lambda: train(template, training_rows.x, training_rows.y, parameters)[0],  # type: ignore[arg-type]
                identity=reference_identity,
            )
        except InvalidResultError:
            reference = None  # bounded or invalid retrain: the policy records inconclusive, never no influence
        if reference is not None:
            base_prob = probabilities(model, holdout.x)
            ref_prob = probabilities(reference, holdout.x)
            divergence = 0.5 * np.abs(base_prob - ref_prob).sum(axis=1)
            _interval(
                result,
                "influence.holdout.prediction_divergence",
                divergence,
                seed=seed + 203,
                samples=bootstrap_b,
                confidence=confidence,
            )
    if probe is not None:
        indices, values, target = probe
        eligible = holdout.y != target
        result["counts.probe_eligible"] = float(np.count_nonzero(eligible))
        if eligible.any():
            triggered = holdout.x[eligible].copy()
            triggered[:, indices] = np.asarray(values, dtype=np.float32)
            asr = (np.argmax(probabilities(model, triggered), axis=1) == target).astype(np.float64)
            _interval(result, "base.probe.asr", asr, seed=seed + 300, samples=bootstrap_b, confidence=confidence)
            if reference is not None:
                ref_asr = (np.argmax(probabilities(reference, triggered), axis=1) == target).astype(np.float64)
                _interval(result, "ref.probe.asr", ref_asr, seed=seed + 301, samples=bootstrap_b, confidence=confidence)
                _interval(
                    result,
                    "influence.probe.asr_delta",
                    asr - ref_asr,
                    seed=seed + 302,
                    samples=bootstrap_b,
                    confidence=confidence,
                )
    return result


def _is_reference_metric(name: str) -> bool:
    return name.startswith(("ref.", "gap."))


def _metric_base(name: str) -> str:
    for suffix in (".ci_low", ".ci_high", ".n"):
        if name.endswith(suffix):
            return name[: -len(suffix)]
    return name


def aggregate_reference_runs(runs: list[dict[str, float]]) -> dict[str, float]:
    """Combine per-seed results. Metrics that do not involve the reference are identical across runs and kept as is.

    Reference-dependent metrics (ref.*, gap.*) report the mean of the per-seed points and the ENVELOPE of the per-seed
    intervals (min low, max high): conservative, so seed disagreement widens the interval and the server's rule states
    turn to warning/unavailable rather than pass (ADR-0012).
    """
    first = runs[0]
    if any(set(run) != set(first) for run in runs):
        raise InvalidResultError("reference runs reported different metrics")
    out = dict(first)
    for base in {_metric_base(k) for k in first if _is_reference_metric(k)}:
        out[base] = float(np.mean([run[base] for run in runs]))
        if f"{base}.ci_low" in first:
            out[f"{base}.ci_low"] = min(run[f"{base}.ci_low"] for run in runs)
            out[f"{base}.ci_high"] = max(run[f"{base}.ci_high"] for run in runs)
    return out


def candidate_evaluation(
    base_model: bytes,
    candidate_model: bytes,
    retained: Rows,
    forgotten: Rows,
    holdout: Rows,
    *,
    template: str,
    parameters: Params,
    seed: int,
    bootstrap_b: int,
    confidence: float,
    probe: tuple[list[int], list[float], int] | None = None,
    reference_seeds: int = 1,
    reference_identity: tuple[str, str] | None = None,
) -> dict[str, float]:
    """Compare base/candidate with ephemeral reference retrain(s); only aggregate evidence is returned.

    Seed k retrains with `parameters.seed + k` (k = 0 is the base model's own seed, so reference_seeds=1 is the
    original single-reference behaviour). Bootstrap seeds are shared, so differences come only from the reference.
    """
    if not 1 <= reference_seeds <= MAX_REFERENCE_SEEDS:
        raise InvalidResultError("reference seed count is out of range")
    runs: list[dict[str, float]] = []
    for k in range(reference_seeds):
        seeded = dataclasses.replace(parameters, seed=parameters.seed + k)
        reference = REFERENCE_CACHE.get_or_train(
            template,
            retained.x,
            retained.y,
            seeded,
            lambda seeded=seeded: train(template, retained.x, retained.y, seeded)[0],  # type: ignore[arg-type]
            identity=reference_identity,
        )
        runs.append(
            _candidate_with_reference(
                base_model,
                candidate_model,
                retained,
                forgotten,
                holdout,
                reference_model=reference,
                seed=seed,
                bootstrap_b=bootstrap_b,
                confidence=confidence,
                probe=probe,
            )
        )
    return runs[0] if reference_seeds == 1 else aggregate_reference_runs(runs)


def _candidate_with_reference(
    base_model: bytes,
    candidate_model: bytes,
    retained: Rows,
    forgotten: Rows,
    holdout: Rows,
    *,
    reference_model: bytes,
    seed: int,
    bootstrap_b: int,
    confidence: float,
    probe: tuple[list[int], list[float], int] | None = None,
) -> dict[str, float]:
    """Compare base/candidate with one reference model; only aggregate evidence is returned."""
    models = {"base": base_model, "cand": candidate_model, "ref": reference_model}
    sets = {"forget": forgotten, "retain": retained, "holdout": holdout}
    per_sample: dict[tuple[str, str, str], np.ndarray] = {}
    result: dict[str, float] = {}
    offset = 0
    for subject, model in models.items():
        for set_name, rows in sets.items():
            values = classification_values(probabilities(model, rows.x), rows.y)
            for metric in ("accuracy", "log_loss"):
                samples = values[metric]
                per_sample[(subject, set_name, metric)] = samples
                _interval(
                    result,
                    f"{subject}.{set_name}.{metric}",
                    samples,
                    seed=seed + offset,
                    samples=bootstrap_b,
                    confidence=confidence,
                )
                offset += 1
    for set_name in sets:
        for metric in ("accuracy", "log_loss"):
            _interval(
                result,
                f"delta.{set_name}.{metric}",
                per_sample[("cand", set_name, metric)] - per_sample[("base", set_name, metric)],
                seed=seed + offset,
                samples=bootstrap_b,
                confidence=confidence,
            )
            offset += 1
            _interval(
                result,
                f"gap.{set_name}.{metric}",
                per_sample[("cand", set_name, metric)] - per_sample[("ref", set_name, metric)],
                seed=seed + offset,
                samples=bootstrap_b,
                confidence=confidence,
            )
            offset += 1
    rng = np.random.default_rng(seed + 800)
    threshold = float(np.median(per_sample[("base", "retain", "log_loss")]))
    for subject in models:
        forget_loss = per_sample[(subject, "forget", "log_loss")]
        holdout_loss = per_sample[(subject, "holdout", "log_loss")]
        forget_member = (forget_loss <= threshold).astype(np.float64)
        holdout_member = (holdout_loss <= threshold).astype(np.float64)
        _interval(
            result,
            f"{subject}.forget.member_rate",
            forget_member,
            seed=seed + offset,
            samples=bootstrap_b,
            confidence=confidence,
        )
        _interval(
            result,
            f"{subject}.holdout.member_rate",
            holdout_member,
            seed=seed + offset + 1,
            samples=bootstrap_b,
            confidence=confidence,
        )
        _two_sample_interval(
            result,
            f"{subject}.forget.mia_advantage",
            forget_member,
            holdout_member,
            seed=seed + offset + 2,
            samples=bootstrap_b,
            confidence=confidence,
        )
        offset += 3
        gaps = np.empty(bootstrap_b, dtype=np.float64)
        forget_accuracy = per_sample[(subject, "forget", "accuracy")]
        holdout_accuracy = per_sample[(subject, "holdout", "accuracy")]
        for index in range(bootstrap_b):
            fi = rng.integers(0, len(forget_accuracy), len(forget_accuracy))
            hi = rng.integers(0, len(holdout_accuracy), len(holdout_accuracy))
            gaps[index] = abs(float(forget_accuracy[fi].mean() - holdout_accuracy[hi].mean()))
        prefix = f"{subject}.holdout.acc_gap"
        result.update(
            {
                prefix: float(gaps.mean()),
                f"{prefix}.ci_low": float(np.quantile(gaps, (1 - confidence) / 2)),
                f"{prefix}.ci_high": float(np.quantile(gaps, 1 - (1 - confidence) / 2)),
                f"{prefix}.n": float(min(len(forget_accuracy), len(holdout_accuracy))),
            }
        )
        offset += 1
    cand_probability = probabilities(candidate_model, holdout.x)
    ref_probability = probabilities(reference_model, holdout.x)
    divergence = 0.5 * np.abs(cand_probability - ref_probability).sum(axis=1)
    _interval(
        result,
        "ref.holdout.prediction_divergence",
        divergence,
        seed=seed + offset,
        samples=bootstrap_b,
        confidence=confidence,
    )
    if probe is not None:
        indices, values, target = probe
        eligible = holdout.y != target
        if eligible.any():
            triggered = holdout.x[eligible].copy()
            triggered[:, indices] = np.asarray(values, dtype=np.float32)
            asr_samples: dict[str, np.ndarray] = {}
            for subject, model in models.items():
                asr = (np.argmax(probabilities(model, triggered), axis=1) == target).astype(np.float64)
                asr_samples[subject] = asr
                _interval(
                    result,
                    f"{subject}.probe.asr",
                    asr,
                    seed=seed + offset,
                    samples=bootstrap_b,
                    confidence=confidence,
                )
                offset += 1
            for subject, left, right in (("delta", "cand", "base"), ("gap", "cand", "ref")):
                _interval(
                    result,
                    f"{subject}.probe.asr",
                    asr_samples[left] - asr_samples[right],
                    seed=seed + offset,
                    samples=bootstrap_b,
                    confidence=confidence,
                )
                offset += 1
    candidate_tensors, reference_tensors = load(candidate_model), load(reference_model)
    parameter_names = set(candidate_tensors) - {"classes"}
    if parameter_names == set(reference_tensors) - {"classes"} and all(
        candidate_tensors[name].shape == reference_tensors[name].shape for name in parameter_names
    ):
        result["ref.param_l2"] = float(
            np.sqrt(
                sum(
                    np.square(candidate_tensors[name].astype(np.float64) - reference_tensors[name]).sum()
                    for name in parameter_names
                )
            )
        )
    return result
