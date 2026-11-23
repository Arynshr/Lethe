"""Conformance for the fine_tune stub: valid manifest, cannot execute."""

from __future__ import annotations

import pytest
from lethe_fine_tune.strategy import FineTune, StrategyNotImplementedError


def test_manifest_is_valid_and_hardware_declared() -> None:
    m = FineTune().describe()
    assert m["name"] == "fine_tune" and m["version"] == "0.1.0" and m["api_version"] == "v1"
    assert m["min_hardware"] == "cpu"
    assert m["exact_unlearning"] is False  # stubs never claim exactness
    assert m["job_spec_schema"]["type"] == "object"


def test_stub_never_executes() -> None:
    s = FineTune()
    with pytest.raises(StrategyNotImplementedError):
        s.plan({}, None)
    with pytest.raises(StrategyNotImplementedError):
        s.execute({}, None)
