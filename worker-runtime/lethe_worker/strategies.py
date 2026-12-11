"""Plugin discovery: entry-point group `lethe.strategies` + package allowlist;
duplicates refuse to start."""

from __future__ import annotations

import logging
from collections.abc import Sequence
from importlib.metadata import entry_points
from typing import Any, Protocol, runtime_checkable

from lethe_worker.errors import LetheError

GROUP = "lethe.strategies"
# Adding a strategy = new package + an entry here + image rebuild.
ALLOWLIST: tuple[str, ...] = (
    "lethe_sisa",
    "lethe_gradient_reversal",
    "lethe_fisher_diag",
    "lethe_nb_decrement",
    "lethe_fine_tune",
    "lethe_full_retrain",
)

log = logging.getLogger("lethe.worker")

StrategyKey = tuple[str, str]


@runtime_checkable
class Strategy(Protocol):
    """Structural contract (lethe.md §7.1). Plugins never import worker modules; they only receive `ctx`."""

    def describe(self) -> dict[str, Any]: ...
    def plan(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]: ...
    def execute(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]: ...


def discover(allowlist: Sequence[str] = ALLOWLIST) -> dict[StrategyKey, Strategy]:
    found: dict[StrategyKey, Strategy] = {}
    for ep in entry_points(group=GROUP):
        pkg = ep.value.split(":", 1)[0].split(".", 1)[0]
        if pkg not in allowlist:
            log.warning("strategy.ignored", extra={"fields": {"package": pkg[:64]}})
            continue
        cls: Any = ep.load()
        inst: Any = cls()
        if not isinstance(inst, Strategy):
            raise LetheError("invalid_plugin", "plugin does not implement the strategy contract", retryable=False)
        meta: dict[str, Any] = inst.describe()
        key: StrategyKey = (str(meta["name"]), str(meta["version"]))
        if key in found:
            raise LetheError("duplicate_strategy", "duplicate strategy name/version", retryable=False)
        found[key] = inst
    return found
