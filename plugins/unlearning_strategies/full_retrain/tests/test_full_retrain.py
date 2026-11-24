"""Conformance for the full_retrain stub: valid manifest, cannot execute."""

from __future__ import annotations

import pytest
from lethe_full_retrain.strategy import FullRetrain, StrategyNotImplementedError


def test_manifest_is_valid_and_hardware_declared() -> None:
    m = FullRetrain().describe()
    assert m["name"] == "full_retrain" and m["version"] == "0.1.1" and m["api_version"] == "v1"
    assert m["min_hardware"] == "gpu"
    assert m["exact_unlearning"] is False  # stubs never claim exactness
    assert m["job_spec_schema"]["type"] == "object"


def test_stub_never_executes() -> None:
    s = FullRetrain()
    with pytest.raises(StrategyNotImplementedError):
        s.plan({}, None)
    with pytest.raises(StrategyNotImplementedError):
        s.execute({}, None)
