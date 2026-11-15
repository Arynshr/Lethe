"""Shared fixtures must match contracts/worker schemas (contract layer, testing.md §1)."""

import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


def test_claim_fixture_matches_schema_keys() -> None:
    schema = json.loads((ROOT / "contracts/worker/claim.request.schema.json").read_text())
    fixture = json.loads((ROOT / "tests/fixtures/claim_request.valid.json").read_text())
    assert set(schema.get("required", [])) <= set(fixture)
    if schema.get("additionalProperties") is False:
        assert set(fixture) <= set(schema["properties"])
