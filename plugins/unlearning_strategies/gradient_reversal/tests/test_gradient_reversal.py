"""Conformance for the gradient_reversal stub: valid manifest, cannot execute."""

from __future__ import annotations

import pytest
from lethe_gradient_reversal.strategy import (
    GradientReversal,
    StrategyNotImplementedError,
)


def test_manifest_is_valid_and_hardware_declared() -> None:
    m = GradientReversal().describe()
    assert m["name"] == "gradient_reversal" and m["version"] == "0.1.0" and m["api_version"] == "v1"
    assert m["min_hardware"] == "cpu"
    assert m["exact_unlearning"] is False  # stubs never claim exactness
    assert m["job_spec_schema"]["type"] == "object"


def test_stub_never_executes() -> None:
    s = GradientReversal()
    with pytest.raises(StrategyNotImplementedError):
        s.plan({}, None)
    with pytest.raises(StrategyNotImplementedError):
        s.execute({}, None)
