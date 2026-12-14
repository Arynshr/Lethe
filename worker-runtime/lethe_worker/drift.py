"""Two-sample Kolmogorov-Smirnov drift detector (ADR-0004 §2). Pure numpy: no scipy, no river.

Per-feature KS on a reference batch vs a current batch; the drift score is the largest statistic and the p-value is
Bonferroni-corrected across features. Inputs are bounded and finite-only; anything else raises (never best-effort).
"""

from __future__ import annotations

import math
from dataclasses import dataclass

import numpy as np
from numpy.typing import NDArray

from lethe_worker.errors import InvalidResultError

MIN_SAMPLES = 30
MAX_SAMPLES = 200_000
MAX_FEATURES = 1024
_SERIES_TERMS = 100


def bounded(x: NDArray[np.floating]) -> NDArray[np.floating]:
    """Deterministic stride subsample so an oversized reference still fits MAX_SAMPLES (no RNG, reproducible)."""
    n = int(x.shape[0])
    if n <= MAX_SAMPLES:
        return x
    return x[:: -(-n // MAX_SAMPLES)]


def load_batch(data: bytes) -> NDArray[np.float32]:
    """Parse an uploaded drift batch (safetensors, tensor X, optional y). Checksum is verified by the caller first."""
    from lethe_worker.serialization import bounded_load as load

    try:
        t = load(data)
    except Exception as e:  # noqa: BLE001 - parser errors are untrusted-input failures
        raise InvalidResultError("batch is not valid safetensors") from e
    if set(t) not in ({"X"}, {"X", "y"}):
        raise InvalidResultError("batch needs tensor X and optionally y")
    x = t["X"]
    if x.dtype != np.float32 or x.ndim != 2:
        raise InvalidResultError("batch tensor has wrong dtype or shape")
    return x


def load_batch_xy(data: bytes) -> tuple[NDArray[np.float32], NDArray[np.int64] | None]:
    """Like `load_batch` but also returns the optional integer labels `y` (1-D, one per row, non-negative)."""
    from lethe_worker.serialization import bounded_load as load

    x = load_batch(data)
    try:
        t = load(data)
    except Exception as e:  # noqa: BLE001
        raise InvalidResultError("batch is not valid safetensors") from e
    if "y" not in t:
        return x, None
    y = t["y"]
    if (
        y.dtype.kind != "i"
        or y.dtype.itemsize not in (4, 8)
        or y.ndim != 1
        or y.shape[0] != x.shape[0]
        or (y.size and int(y.min()) < 0)
    ):
        raise InvalidResultError("batch labels have wrong dtype, shape or values")
    return x, y.astype(np.int64)


MAX_EVAL_SAMPLES = 50_000  # bounds the bootstrap; a deterministic stride keeps the rows paired


def _accuracy_values(probabilities: NDArray[np.floating], y: NDArray[np.int64]) -> NDArray[np.float64]:
    if probabilities.ndim != 2 or probabilities.shape[0] != y.shape[0]:
        raise InvalidResultError("model output does not match the batch")
    if int(y.max()) >= probabilities.shape[1]:
        raise InvalidResultError("batch has a label outside the model's classes")
    return (np.argmax(probabilities, axis=1) == y).astype(np.float64)


def labelled_comparison(
    current_probabilities: NDArray[np.floating],
    rollback_probabilities: NDArray[np.floating] | None,
    y: NDArray[np.int64],
    *,
    seed: int,
    samples: int,
    confidence: float,
) -> dict[str, float]:
    """Aggregate accuracy of the current model (and rollback target) on a labelled batch, plus a paired bootstrap
    interval of (rollback - current) accuracy. Only aggregates leave the worker; per-sample values never do.

    The paired difference is what matters for a rollback decision: both models see exactly the same rows, so the
    interval measures the models, not the batch.
    """
    from lethe_worker.statistics import percentile_interval

    if y.shape[0] < MIN_SAMPLES:
        raise InvalidResultError("labelled batch is too small")
    stride = -(-y.shape[0] // MAX_EVAL_SAMPLES)
    y = y[::stride]
    current = _accuracy_values(current_probabilities[::stride], y)
    out: dict[str, float] = {"batch.n": float(y.shape[0]), "batch.current.accuracy": float(current.mean())}
    if rollback_probabilities is None:
        return out
    rollback = _accuracy_values(rollback_probabilities[::stride], y)
    point, low, high, _ = percentile_interval(
        rollback - current, lambda v: float(np.mean(v)), seed=seed, samples=samples, confidence=confidence
    )
    out["batch.rollback.accuracy"] = float(rollback.mean())
    out["batch.delta.accuracy"] = point
    out["batch.delta.accuracy.ci_low"] = low
    out["batch.delta.accuracy.ci_high"] = high
    return out


@dataclass(frozen=True)
class DriftResult:
    """score = max per-feature KS statistic in [0, 1]; p_value is corrected; triggered = p_value < alpha."""

    score: float
    p_value: float
    features: int
    triggered: bool


def _check(name: str, a: NDArray[np.floating]) -> NDArray[np.float64]:
    x = np.asarray(a, dtype=np.float64)
    if x.ndim == 1:
        x = x.reshape(-1, 1)
    if x.ndim != 2 or not (MIN_SAMPLES <= x.shape[0] <= MAX_SAMPLES) or not (1 <= x.shape[1] <= MAX_FEATURES):
        raise InvalidResultError(f"{name}: bad shape")
    if not np.isfinite(x).all():
        raise InvalidResultError(f"{name}: non-finite values")
    return x


def _ks_stat(a: NDArray[np.float64], b: NDArray[np.float64]) -> float:
    a, b = np.sort(a), np.sort(b)
    grid = np.concatenate([a, b])
    cdf_a = np.searchsorted(a, grid, side="right") / a.size
    cdf_b = np.searchsorted(b, grid, side="right") / b.size
    return float(np.max(np.abs(cdf_a - cdf_b)))


def _p_value(d: float, n: int, m: int) -> float:
    """Asymptotic Kolmogorov distribution with the Stephens small-sample correction."""
    ne = n * m / (n + m)
    lam = (math.sqrt(ne) + 0.12 + 0.11 / math.sqrt(ne)) * d
    if lam < 1e-9:
        return 1.0
    s = sum(2.0 * (-1) ** (j - 1) * math.exp(-2.0 * j * j * lam * lam) for j in range(1, _SERIES_TERMS + 1))
    return min(1.0, max(0.0, s))


def ks_drift(reference: NDArray[np.floating], current: NDArray[np.floating], alpha: float = 0.01) -> DriftResult:
    """Compare two batches (rows = samples, columns = features). alpha is configuration, never inline."""
    if not (0.0 < alpha < 1.0):
        raise InvalidResultError("alpha out of range")
    ref, cur = _check("reference", reference), _check("current", current)
    if ref.shape[1] != cur.shape[1]:
        raise InvalidResultError("feature count mismatch")
    k = ref.shape[1]
    stats = [_ks_stat(ref[:, i], cur[:, i]) for i in range(k)]
    worst = max(stats)
    p = min(1.0, _p_value(worst, ref.shape[0], cur.shape[0]) * k)  # Bonferroni across features
    return DriftResult(score=worst, p_value=p, features=k, triggered=p < alpha)
