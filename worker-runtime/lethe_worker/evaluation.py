"""Platform-owned evaluation: forget accuracy, retain accuracy and a loss-threshold membership-inference
signal for base and candidate models."""

from __future__ import annotations

import numpy as np
from safetensors.numpy import load

from lethe_worker.datareader import Rows
from lethe_worker.errors import InvalidResultError

MAX_MIA_SAMPLES = 2000


class _Model:
    def __init__(self, data: bytes) -> None:
        try:
            t = load(data)
        except Exception as e:  # noqa: BLE001
            raise InvalidResultError("model is not valid safetensors") from e
        if set(t) != {"coef", "intercept", "classes"}:
            raise InvalidResultError("model tensors invalid")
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
    if not all(np.isfinite(v) for v in m.values()):
        raise InvalidResultError("non-finite evaluation metric")
    return m
