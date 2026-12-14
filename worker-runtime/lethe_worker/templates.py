"""Bounded deterministic numpy templates shared by training and evaluation."""

from __future__ import annotations

from dataclasses import dataclass
from typing import Literal

import numpy as np

from lethe_worker import naive_bayes
from lethe_worker.errors import InvalidResultError
from lethe_worker.serialization import bounded_load as load
from lethe_worker.serialization import canonical_save

TemplateName = Literal["logreg_softmax", "mlp_small", "gaussian_nb"]
MAX_FEATURES = 128
MAX_CLASSES = 20


@dataclass(frozen=True)
class Params:
    epochs: int = 25
    batch_size: int = 128
    learning_rate: float = 0.05
    l2: float = 0.0001
    seed: int = 7
    hidden_units: int = 32

    def validate(self, template: TemplateName, n_features: int, n_classes: int) -> None:
        count = (n_features + 1) * n_classes
        cap = 4_000
        if template == "gaussian_nb":
            count, cap = n_classes * (2 * n_features + 1), 5_200
        if template == "mlp_small":
            count = (n_features + 1) * self.hidden_units + (self.hidden_units + 1) * n_classes
            cap = 20_000
        if not (
            1 <= self.epochs <= 50
            and 1 <= self.batch_size <= 512
            and 0.000001 <= self.learning_rate <= 1.0
            and 0.0 <= self.l2 <= 1.0
            and 1 <= self.hidden_units <= 64
            and 1 <= n_features <= MAX_FEATURES
            and 2 <= n_classes <= MAX_CLASSES
            and count <= cap
        ):
            raise InvalidResultError("template parameters exceed the installed bounds")


def _softmax(scores: np.ndarray) -> np.ndarray:
    shifted = scores - scores.max(axis=1, keepdims=True)
    exp = np.exp(np.clip(shifted, -60.0, 0.0))
    return exp / exp.sum(axis=1, keepdims=True)


def _labels(y: np.ndarray) -> tuple[np.ndarray, np.ndarray]:
    classes = np.unique(y).astype(np.int64)
    if len(classes) < 2 or not np.array_equal(classes, np.arange(len(classes), dtype=np.int64)):
        raise InvalidResultError("labels must be contiguous and every class must be present")
    return classes, y.astype(np.int64, copy=False)


def _batches(n: int, size: int, rng: np.random.Generator) -> list[np.ndarray]:
    order = rng.permutation(n)
    return [order[i : i + size] for i in range(0, n, size)]


def train(template: TemplateName, x: np.ndarray, y: np.ndarray, params: Params) -> tuple[bytes, dict[str, float]]:
    if x.ndim != 2 or y.ndim != 1 or len(x) != len(y) or len(x) < 2 or not np.isfinite(x).all():
        raise InvalidResultError("training rows are invalid")
    classes, yi = _labels(y)
    params.validate(template, x.shape[1], len(classes))
    rng = np.random.default_rng(params.seed)
    xf = np.ascontiguousarray(x, dtype=np.float64)
    if template == "gaussian_nb":
        tensors = naive_bayes.fit(xf, yi, len(classes))
    elif template == "logreg_softmax":
        tensors = _train_logreg(xf, yi, len(classes), params, rng)
    else:
        tensors = _train_mlp(xf, yi, len(classes), params, rng)
    tensors["classes"] = classes
    model = canonical_save(
        {k: np.ascontiguousarray(v) for k, v in tensors.items()},
        metadata={"template": template, "version": "1"},
    )
    prob = probabilities(model, x)
    loss = float(-np.log(np.clip(prob[np.arange(len(yi)), yi], 1e-12, 1.0)).mean())
    predicted = np.asarray(np.argmax(prob, axis=1), dtype=np.int64)
    return model, {
        "train_accuracy": float(np.count_nonzero(predicted == yi) / len(yi)),
        "train_log_loss": loss,
        "n_samples": float(len(x)),
        "n_features": float(x.shape[1]),
        "n_classes": float(len(classes)),
    }


def _train_logreg(
    x: np.ndarray, y: np.ndarray, classes: int, p: Params, rng: np.random.Generator
) -> dict[str, np.ndarray]:
    w = np.zeros((classes, x.shape[1]), dtype=np.float64)
    b = np.zeros(classes, dtype=np.float64)
    for _ in range(p.epochs):
        for idx in _batches(len(x), p.batch_size, rng):
            delta = _softmax(x[idx] @ w.T + b)
            delta[np.arange(len(idx)), y[idx]] -= 1.0
            w -= p.learning_rate * (delta.T @ x[idx] / len(idx) + p.l2 * w)
            b -= p.learning_rate * delta.mean(axis=0)
    return {"coef": w.astype(np.float32), "intercept": b.astype(np.float32)}


def _train_mlp(
    x: np.ndarray, y: np.ndarray, classes: int, p: Params, rng: np.random.Generator
) -> dict[str, np.ndarray]:
    w1 = rng.normal(0.0, np.sqrt(2.0 / x.shape[1]), (x.shape[1], p.hidden_units))
    b1 = np.zeros(p.hidden_units, dtype=np.float64)
    w2 = rng.normal(0.0, np.sqrt(2.0 / p.hidden_units), (p.hidden_units, classes))
    b2 = np.zeros(classes, dtype=np.float64)
    for _ in range(p.epochs):
        for idx in _batches(len(x), p.batch_size, rng):
            xb, yb = x[idx], y[idx]
            z1 = xb @ w1 + b1
            hidden = np.maximum(z1, 0.0)
            delta2 = _softmax(hidden @ w2 + b2)
            delta2[np.arange(len(idx)), yb] -= 1.0
            delta2 /= len(idx)
            grad_w2, grad_b2 = hidden.T @ delta2 + p.l2 * w2, delta2.sum(axis=0)
            delta1 = (delta2 @ w2.T) * (z1 > 0.0)
            grad_w1, grad_b1 = xb.T @ delta1 + p.l2 * w1, delta1.sum(axis=0)
            w1 -= p.learning_rate * grad_w1
            b1 -= p.learning_rate * grad_b1
            w2 -= p.learning_rate * grad_w2
            b2 -= p.learning_rate * grad_b2
    return {
        "w1": w1.astype(np.float32),
        "b1": b1.astype(np.float32),
        "w2": w2.astype(np.float32),
        "b2": b2.astype(np.float32),
    }


def probabilities(model: bytes, x: np.ndarray) -> np.ndarray:
    try:
        tensors = load(model)
    except Exception as exc:  # noqa: BLE001
        raise InvalidResultError("model is not valid safetensors") from exc
    xf = np.asarray(x, dtype=np.float64)
    if not np.isfinite(xf).all():
        raise InvalidResultError("model input is not finite")
    if frozenset(tensors) == naive_bayes.KEYS:
        return naive_bayes.probabilities({k: np.asarray(v, dtype=np.float64) for k, v in tensors.items()}, xf)
    if set(tensors) == {"coef", "intercept", "classes"}:
        coef, intercept = tensors["coef"], tensors["intercept"]
        if coef.ndim == 3:
            probs: list[np.ndarray] = []
            for weights, bias in zip(coef, intercept, strict=True):
                scores = xf @ weights.T + bias
                if scores.shape[1] == 1:
                    positive = 1.0 / (1.0 + np.exp(-np.clip(scores[:, 0], -60.0, 60.0)))
                    probs.append(np.column_stack([1.0 - positive, positive]))
                else:
                    probs.append(_softmax(scores))
            return np.mean(probs, axis=0)
        if coef.ndim != 2 or intercept.shape != (coef.shape[0],):
            raise InvalidResultError("model tensors invalid")
        scores = xf @ coef.T + intercept
        if scores.shape[1] == 1:
            positive = 1.0 / (1.0 + np.exp(-np.clip(scores[:, 0], -60.0, 60.0)))
            return np.column_stack([1.0 - positive, positive])
        return _softmax(scores)
    if set(tensors) == {"w1", "b1", "w2", "b2", "classes"}:
        if tensors["w1"].ndim == 3:
            outputs: list[np.ndarray] = []
            for w1, b1, w2, b2 in zip(tensors["w1"], tensors["b1"], tensors["w2"], tensors["b2"], strict=True):
                hidden = np.maximum(xf @ w1 + b1, 0.0)
                outputs.append(_softmax(hidden @ w2 + b2))
            return np.mean(outputs, axis=0)
        hidden = np.maximum(xf @ tensors["w1"] + tensors["b1"], 0.0)
        return _softmax(hidden @ tensors["w2"] + tensors["b2"])
    raise InvalidResultError("model tensors invalid")
