"""Bounded gradient-reversal unlearning for installed numpy templates."""

from __future__ import annotations

import json
from importlib import resources
from typing import Any

import numpy as np
from lethe_unlearning_numpy import Model

MAX_MODEL_BYTES = 64 << 20


class GradientReversal:
    def describe(self) -> dict[str, Any]:
        raw = resources.files("lethe_gradient_reversal").joinpath("manifest.json").read_text(encoding="utf-8")
        return json.loads(raw)

    def plan(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        del spec, ctx
        return {"path_taken": "gradient_reversal", "artifacts": [{"kind": "model"}, {"kind": "exclusion_list"}]}

    def execute(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        classification = ctx.classification
        if classification is None or not len(classification.forgotten_pos):
            raise ValueError("forget set has no training rows")
        ref = spec["base_model"]
        model = Model.parse(ctx.read_input(ref["key"], ref["checksum"], MAX_MODEL_BYTES, "models"))
        rows = ctx.read_dataset(spec["dataset"])
        forget = np.isin(rows.pos, classification.forgotten_pos)
        retain = ~forget
        if not bool(forget.any()) or not bool(retain.any()):
            raise ValueError("forget or retain set is empty")
        params = spec.get("strategy_params", {})
        steps = int(params.get("steps", 25))
        rate = float(params.get("learning_rate", 0.01))
        clip = float(params.get("gradient_clip", 1.0))
        divergence = float(params.get("retain_loss_cap", 0.5))
        if not (1 <= steps <= 200 and 0.000001 <= rate <= 0.1 and 0.000001 <= clip <= 10 and 0 <= divergence <= 10):
            raise ValueError("strategy parameters out of bounds")
        base_retain_loss = model.loss(rows.x[retain], rows.y[retain])
        for _ in range(steps):
            ctx.check()
            gradient = Model.clipped(model.gradient(rows.x[forget], rows.y[forget]), clip)
            model.add({name: rate * value for name, value in gradient.items()})
            retain_loss = model.loss(rows.x[retain], rows.y[retain])
            if not np.isfinite(retain_loss) or retain_loss > base_retain_loss + divergence:
                raise ValueError("retain loss divergence guard triggered")
        model_artifact = ctx.write_output("model", model.encode())
        exclusion = ctx.write_output("exclusion_list", classification.exclusion_json())
        return {
            "path_taken": "gradient_reversal",
            "artifacts": [model_artifact, exclusion],
            "metrics": {
                "strategy_steps": float(steps),
                "forget_loss": model.loss(rows.x[forget], rows.y[forget]),
                "retain_loss": model.loss(rows.x[retain], rows.y[retain]),
            },
        }
