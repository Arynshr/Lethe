"""Exact decremental unlearning for Gaussian naive Bayes: subtract the forgotten rows' statistics (ADR-0013)."""

from __future__ import annotations

import json
from importlib import resources
from typing import Any

import numpy as np

from lethe_nb_decrement import core

MAX_MODEL_BYTES = 8 << 20


class NbDecrement:
    def describe(self) -> dict[str, Any]:
        raw = resources.files("lethe_nb_decrement").joinpath("manifest.json").read_text(encoding="utf-8")
        return json.loads(raw)

    def plan(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        del spec, ctx
        return {"path_taken": "nb_decrement", "artifacts": [{"kind": "model"}, {"kind": "exclusion_list"}]}

    def execute(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        classification = ctx.classification
        if classification is None or not len(classification.forgotten_pos):
            raise ValueError("forget set has no training rows")
        if spec.get("strategy_params"):
            raise ValueError("nb_decrement takes no parameters")
        ref = spec["base_model"]
        tensors = core.parse(ctx.read_input(ref["key"], ref["checksum"], MAX_MODEL_BYTES, "models"))
        rows = ctx.read_dataset(
            spec["dataset"]
        )  # train rows, prior exclusions applied: exactly what the base model saw
        forget = np.isin(rows.pos, classification.forgotten_pos)
        if not bool(forget.any()) or bool(forget.all()):
            raise ValueError("forget or retain set is empty")
        ctx.check()
        updated = core.decrement(tensors, rows.x[forget], rows.y[forget])
        model_artifact = ctx.write_output("model", core.encode(updated))
        exclusion = ctx.write_output("exclusion_list", classification.exclusion_json())
        return {
            "path_taken": "nb_decrement",
            "artifacts": [model_artifact, exclusion],
            "metrics": {
                "strategy_steps": 1.0,
                "forget_loss": core.loss(updated, rows.x[forget], rows.y[forget]),
                "retain_loss": core.loss(updated, rows.x[~forget], rows.y[~forget]),
            },
        }
