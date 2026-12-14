"""The worker accepts any well-formed profile identity; the control plane owns what each (id, version) means."""

from typing import Any

import pytest
from pydantic import ValidationError

from lethe_worker.models import EvaluationProfile

BASE: dict[str, Any] = dict(
    min_forget_n=10,
    bootstrap_b=1000,
    confidence=0.95,
    retain_sample=5000,
    loss_margin=0.02,
    mia_margin=0.02,
    asr_floor=0.1,
    retain_drop_max=0.02,
)


def test_default_and_versioned_profiles_are_accepted() -> None:
    assert EvaluationProfile(id="default", version="1", **BASE).reference_seeds == 1
    assert EvaluationProfile(id="tight_v2", version="12", reference_seeds=3, **BASE).version == "12"


@pytest.mark.parametrize("pid", ["", "Default", "1abc", "has-dash", "a" * 33, "sp ace"])
def test_malformed_profile_ids_are_rejected(pid: str) -> None:
    with pytest.raises(ValidationError):
        EvaluationProfile(id=pid, version="1", **BASE)


@pytest.mark.parametrize("version", ["", "0", "01", "v1", "10000", "1.0", "-1"])
def test_malformed_profile_versions_are_rejected(version: str) -> None:
    with pytest.raises(ValidationError):
        EvaluationProfile(id="default", version=version, **BASE)


def test_unknown_fields_are_still_rejected() -> None:
    with pytest.raises(ValidationError):
        EvaluationProfile(id="default", version="1", surprise=1, **BASE)  # type: ignore[call-arg]


def test_zero_asr_gap_tolerance_is_rejected() -> None:
    with pytest.raises(ValidationError):
        EvaluationProfile(id="default", version="2", asr_gap_max=0, **BASE)
