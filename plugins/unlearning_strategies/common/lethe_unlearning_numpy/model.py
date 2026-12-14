"""Small-model cross-entropy gradients; no autograd, dense Hessian or data-derived execution."""

from __future__ import annotations

from dataclasses import dataclass

import numpy as np
from lethe_unlearning_numpy.serialization import bounded_load as load
from lethe_unlearning_numpy.serialization import canonical_save


class ModelInputError(ValueError):
    pass


def _softmax(scores: np.ndarray) -> np.ndarray:
    z = scores - scores.max(axis=1, keepdims=True)
    e = np.exp(np.clip(z, -60.0, 0.0))
    return e / e.sum(axis=1, keepdims=True)


@dataclass
class Model:
    kind: str
    tensors: dict[str, np.ndarray]

    @classmethod
    def parse(cls, data: bytes) -> Model:
        try:
            tensors = {key: np.asarray(value, dtype=np.float64) for key, value in load(data).items()}
        except Exception as exc:  # noqa: BLE001
            raise ModelInputError("model is not valid safetensors") from exc
        keys = set(tensors)
        if keys == {"coef", "intercept", "classes"} and tensors["coef"].ndim == 2:
            kind = "logreg_softmax"
        elif keys == {"w1", "b1", "w2", "b2", "classes"}:
            kind = "mlp_small"
        else:
            raise ModelInputError("model template is not compatible with this strategy")
        if not all(np.isfinite(value).all() for value in tensors.values()):
            raise ModelInputError("model tensors are not finite")
        return cls(kind, tensors)

    @property
    def names(self) -> tuple[str, ...]:
        return ("coef", "intercept") if self.kind == "logreg_softmax" else ("w1", "b1", "w2", "b2")

    def probabilities(self, x: np.ndarray) -> np.ndarray:
        if self.kind == "logreg_softmax":
            return _softmax(x @ self.tensors["coef"].T + self.tensors["intercept"])
        hidden = np.maximum(x @ self.tensors["w1"] + self.tensors["b1"], 0.0)
        return _softmax(hidden @ self.tensors["w2"] + self.tensors["b2"])

    def loss(self, x: np.ndarray, y: np.ndarray) -> float:
        p = self.probabilities(x)
        return float(-np.log(np.clip(p[np.arange(len(y)), y], 1e-12, 1.0)).mean())

    def gradient(self, x: np.ndarray, y: np.ndarray) -> dict[str, np.ndarray]:
        if not len(x):
            raise ModelInputError("gradient set is empty")
        if self.kind == "logreg_softmax":
            delta = self.probabilities(x)
            delta[np.arange(len(y)), y] -= 1.0
            return {"coef": delta.T @ x / len(x), "intercept": delta.mean(axis=0)}
        z1 = x @ self.tensors["w1"] + self.tensors["b1"]
        hidden = np.maximum(z1, 0.0)
        delta2 = self.probabilities(x)
        delta2[np.arange(len(y)), y] -= 1.0
        delta2 /= len(x)
        delta1 = (delta2 @ self.tensors["w2"].T) * (z1 > 0.0)
        return {
            "w1": x.T @ delta1,
            "b1": delta1.sum(axis=0),
            "w2": hidden.T @ delta2,
            "b2": delta2.sum(axis=0),
        }

    def fisher_diagonal(self, x: np.ndarray, y: np.ndarray) -> dict[str, np.ndarray]:
        fisher = {name: np.zeros_like(self.tensors[name]) for name in self.names}
        for index in range(len(x)):
            grad = self.gradient(x[index : index + 1], y[index : index + 1])
            for name in self.names:
                fisher[name] += np.square(grad[name]) / len(x)
        return fisher

    @staticmethod
    def clipped(values: dict[str, np.ndarray], maximum: float) -> dict[str, np.ndarray]:
        norm = float(np.sqrt(sum(float(np.sum(np.square(value))) for value in values.values())))
        scale = min(1.0, maximum / max(norm, 1e-12))
        return {name: value * scale for name, value in values.items()}

    def add(self, update: dict[str, np.ndarray]) -> None:
        for name in self.names:
            self.tensors[name] += update[name]
            if not np.isfinite(self.tensors[name]).all():
                raise ModelInputError("strategy update diverged")

    def encode(self) -> bytes:
        arrays = {
            name: np.ascontiguousarray(value, dtype=np.int64 if name == "classes" else np.float32)
            for name, value in self.tensors.items()
        }
        return canonical_save(arrays, metadata={"template": self.kind, "version": "1"})
