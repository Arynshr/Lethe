"""Bounded diagonal empirical-Fisher forgetting for installed numpy templates."""

from __future__ import annotations

import json
from importlib import resources
from typing import Any

import numpy as np
from lethe_unlearning_numpy import Model

MAX_MODEL_BYTES = 64 << 20


class FisherDiag:
    def describe(self) -> dict[str, Any]:
        raw = resources.files("lethe_fisher_diag").joinpath("manifest.json").read_text(encoding="utf-8")
        return json.loads(raw)

    def plan(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        del spec, ctx
        return {"path_taken": "fisher_diag", "artifacts": [{"kind": "model"}, {"kind": "exclusion_list"}]}

    def execute(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        classification = ctx.classification
        if classification is None or not len(classification.forgotten_pos):
            raise ValueError("forget set has no training rows")
        ref = spec["base_model"]
        model = Model.parse(ctx.read_input(ref["key"], ref["checksum"], MAX_MODEL_BYTES, "models"))
        rows = ctx.read_dataset(spec["dataset"])
        forget = np.isin(rows.pos, classification.forgotten_pos)
        retain_idx = np.flatnonzero(~forget)
        params = spec.get("strategy_params", {})
        sample_cap = int(params.get("fisher_samples", 1000))
        damping = float(params.get("damping", 0.01))
        scale = float(params.get("scale", 0.01))
        clip = float(params.get("update_clip", 1.0))
        seed = int(params.get("seed", 7))
        noise = float(params.get("noise", 0.0))
        if not (
            1 <= sample_cap <= 2000
            and 0.000001 <= damping <= 10
            and 0.000001 <= scale <= 1
            and 0.000001 <= clip <= 10
            and 0 <= noise <= 0.01
        ):
            raise ValueError("strategy parameters out of bounds")
        rng = np.random.default_rng(seed)
        sampled = np.sort(rng.permutation(retain_idx)[: min(sample_cap, len(retain_idx))])
        fisher = model.fisher_diagonal(rows.x[sampled], rows.y[sampled])
        forget_gradient = model.gradient(rows.x[forget], rows.y[forget])
        update = {name: scale * forget_gradient[name] / (fisher[name] + damping) for name in model.names}
        update = Model.clipped(update, clip)
        if noise:
            update = {
                name: value + rng.normal(0.0, noise, value.shape) / np.sqrt(fisher[name] + damping)
                for name, value in update.items()
            }
            update = Model.clipped(update, clip)
        model.add(update)
        model_artifact = ctx.write_output("model", model.encode())
        exclusion = ctx.write_output("exclusion_list", classification.exclusion_json())
        return {
            "path_taken": "fisher_diag",
            "artifacts": [model_artifact, exclusion],
            "metrics": {
                "fisher_samples": float(len(sampled)),
                "forget_loss": model.loss(rows.x[forget], rows.y[forget]),
                "retain_loss": model.loss(rows.x[retain_idx], rows.y[retain_idx]),
            },
        }
