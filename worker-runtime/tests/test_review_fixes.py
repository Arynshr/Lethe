"""Phase 2 review regressions: crash-recovery workdirs, loop resilience, evaluation metric ranges (contract drift)."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any
from uuid import uuid4

import numpy as np
import pytest
from safetensors.numpy import save

from lethe_worker.client import ApiError
from lethe_worker.datareader import DataReader, build_exclusion
from lethe_worker.errors import InvalidResultError
from lethe_worker.evaluation import EVAL_METRIC_RANGES, check_ranges
from lethe_worker.runner import Runner
from tests.test_train_runner import CAPS, FakeClient, cfg, dataset, make_claim

ROOT = Path(__file__).resolve().parents[2]


def _good() -> dict[str, float]:
    return {
        "forget_acc": 0.1,
        "base_forget_acc": 0.9,
        "retain_acc": 0.95,
        "base_retain_acc": 0.96,
        "mia_advantage": 0.02,
        "base_mia_advantage": 0.2,
        "forgotten_rows": 3.0,
        "retained_rows": 197.0,
    }


def test_metric_ranges_match_the_contract() -> None:
    table = json.loads((ROOT / "contracts/enums.json").read_text())["eval_metrics"]
    mirror = {k: {"min": lo, "max": hi, "integer": i} for k, (lo, hi, i) in EVAL_METRIC_RANGES.items()}
    assert mirror == {k: {"min": v["min"], "max": v["max"], "integer": v["integer"]} for k, v in table.items()}


def test_check_ranges_accepts_honest_metrics() -> None:
    check_ranges(_good())


@pytest.mark.parametrize(
    ("name", "value"),
    [
        ("forget_acc", 20.0),
        ("retain_acc", -4.0),
        ("mia_advantage", -100.0),
        ("mia_advantage", 0.7),
        ("forgotten_rows", -1.0),
        ("retained_rows", 2.5),
        ("forget_acc", float("nan")),
        ("retain_acc", float("inf")),
    ],
)
def test_check_ranges_rejects_impossible_values(name: str, value: float) -> None:
    m = _good()
    m[name] = value
    with pytest.raises(InvalidResultError):
        check_ranges(m)


def test_check_ranges_rejects_missing_and_extra_metrics() -> None:
    m = _good()
    del m["retain_acc"]
    with pytest.raises(InvalidResultError):
        check_ranges(m)
    m = _good()
    m["surprise"] = 1.0
    with pytest.raises(InvalidResultError):
        check_ranges(m)


def test_same_worker_recovers_after_kill_left_a_workdir(tmp_path: Path) -> None:
    """SIGKILL leaves <job>-<attempt>; the reclaim is a new attempt on the same worker and must simply run."""
    claim, _ = make_claim(tmp_path, dataset())
    spec = {**claim.job_spec, "checkpoint_prefix": f"checkpoints/{claim.job_id}"}  # ctx pins the prefix to the job
    claim = claim.model_copy(update={"job_spec": spec})
    leftover = tmp_path / "work" / f"{claim.job_id}-{claim.attempt}"  # what a SIGKILLed attempt 1 leaves behind
    leftover.mkdir(parents=True)
    (leftover / "scratch").write_text("x")
    retry = claim.model_copy(update={"attempt": claim.attempt + 1})
    fc = FakeClient(retry)
    assert Runner(cfg(tmp_path), fc, CAPS, heartbeat_s=3600).run_once()  # type: ignore[arg-type]
    assert not fc.failed and len(fc.completed) == 1


def test_startup_sweep_removes_only_attempt_directories(tmp_path: Path) -> None:
    work = tmp_path / "work"
    stale = work / f"{uuid4()}-3"
    keep = work / "not-a-job-dir"
    stale.mkdir(parents=True)
    keep.mkdir()
    fc = FakeClient(None)
    r = Runner(cfg(tmp_path), fc, CAPS, heartbeat_s=3600)  # type: ignore[arg-type]
    r.stop.set()
    assert r.run_forever() == 0
    assert not stale.exists() and keep.exists()


def test_unprepared_workdir_is_reported_not_fatal(tmp_path: Path) -> None:
    claim, _ = make_claim(tmp_path, dataset())
    (tmp_path / "work").write_text("a file where the workdir root should be")  # mkdir must fail with an OSError
    fc = FakeClient(claim)
    assert Runner(cfg(tmp_path), fc, CAPS, heartbeat_s=3600).run_once()  # type: ignore[arg-type]
    assert [c for c, _ in fc.failed] == ["internal"]


def test_loop_survives_unexpected_errors_and_api_errors(tmp_path: Path) -> None:
    (tmp_path / "work").mkdir()
    calls: list[str] = []

    class Boom(FakeClient):
        def claim(self, caps: dict[str, object], wait_ms: int) -> Any:
            calls.append("claim")
            if len(calls) == 1:
                raise RuntimeError("unexpected")
            if len(calls) == 2:
                raise ApiError(500, "internal")
            r.stop.set()
            return None

    r = Runner(cfg(tmp_path), Boom(None), CAPS, heartbeat_s=3600)  # type: ignore[arg-type]
    assert r.run_forever(idle=lambda _s: None) == 0
    assert len(calls) == 3


def test_numpy_is_importable_for_range_checks() -> None:
    assert bool(np.isfinite(0.5))


def test_classification_counts_sum_to_the_submitted_unique_ids() -> None:
    """The server reconciles unknown + already + forgotten == submitted; an honest worker must satisfy it."""
    data = save(
        {
            "X": np.zeros((5, 2), dtype=np.float32),
            "y": np.zeros(5, dtype=np.int64),
            "ids": np.arange(7, 12, dtype=np.int64),
        }
    )
    reader = DataReader(lambda _k, _c, _m: data)
    ds = {"key": "datasets/d", "checksum": "0" * 64, "size_bytes": len(data)}
    excl = {"key": "models/e", "checksum": "0" * 64}
    old = DataReader(lambda k, _c, _m: build_exclusion([9]) if k == "models/e" else data)
    requested = ["7", "8", "9", "999", "007", "not-a-number"]  # new, new, already, unknown, non-canonical, non-numeric
    cls = old.classify(ds, excl, requested)
    assert cls.counts() == {"unknown": 3, "already_forgotten": 1, "forgotten": 2}
    assert sum(cls.counts().values()) == len(requested)
    assert sum(reader.classify(ds, None, requested).counts().values()) == len(requested)
