"""External hardware required: full retrain from scratch (stub, GPU only).

Stub: declares its manifest so it can register (disabled) and be reviewed, but never executes. It has no entry in
the control plane's path table (policy.unlearnStrategies), so it cannot be selected even if an admin enables it
(ADR-0004 §1). Uses only the `ctx` handle (SEC-RUN-03).
"""

from __future__ import annotations

import json
from importlib import resources
from typing import Any


class StrategyNotImplementedError(RuntimeError):
    """Raised by stubs; the worker reports a non-retryable failure."""


class FullRetrain:
    """Strategy contract: describe / plan / execute (lethe.md §7.1)."""

    def describe(self) -> dict[str, Any]:
        raw = resources.files("lethe_full_retrain").joinpath("manifest.json").read_text(encoding="utf-8")
        meta: dict[str, Any] = json.loads(raw)
        return meta

    def plan(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        raise StrategyNotImplementedError("full_retrain is a stub")

    def execute(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        raise StrategyNotImplementedError("full_retrain is a stub")
