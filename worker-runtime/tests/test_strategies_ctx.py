"""Discovery refusal rules and the plugin ctx confinement (SEC-RUN-02/03, SEC-ART-09)."""

from __future__ import annotations

import hashlib
from pathlib import Path
from typing import Any
from uuid import uuid4

import pytest

from lethe_worker import strategies
from lethe_worker.ctx import JobCtx
from lethe_worker.errors import ArtifactCorruptError, InvalidResultError, LetheError
from lethe_worker.models import Checkpoint, Slot


class _Plugin:
    def __init__(self, name: str = "p", version: str = "1.0.0") -> None:
        self._m = {"name": name, "version": version}

    def describe(self) -> dict[str, Any]:
        return self._m

    def plan(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        return {}

    def execute(self, spec: dict[str, Any], ctx: Any) -> dict[str, Any]:
        return {}


class _EP:
    def __init__(self, value: str, cls: type) -> None:
        self.value, self._cls = value, cls

    def load(self) -> type:
        return self._cls


def _patch(monkeypatch: pytest.MonkeyPatch, eps: list[_EP]) -> None:
    def fake_entry_points(*, group: str) -> list[_EP]:
        del group
        return eps

    monkeypatch.setattr(strategies, "entry_points", fake_entry_points)


def test_duplicate_strategy_refuses_to_start(monkeypatch: pytest.MonkeyPatch) -> None:
    _patch(monkeypatch, [_EP("lethe_sisa.a:P", _Plugin), _EP("lethe_sisa.b:P", _Plugin)])
    with pytest.raises(LetheError) as e:
        strategies.discover(("lethe_sisa",))
    assert e.value.code == "duplicate_strategy"


def test_non_allowlisted_package_is_ignored(monkeypatch: pytest.MonkeyPatch) -> None:
    _patch(monkeypatch, [_EP("evil_pkg.x:P", _Plugin)])
    assert strategies.discover(("lethe_sisa",)) == {}


def test_object_without_the_contract_is_refused(monkeypatch: pytest.MonkeyPatch) -> None:
    _patch(monkeypatch, [_EP("lethe_sisa.x:O", object)])
    with pytest.raises(LetheError):
        strategies.discover(("lethe_sisa",))


def _ctx(
    tmp: Path, job: Any, resume: Checkpoint | None = None, prefix: str | None = None
) -> tuple[JobCtx, list[tuple[str, str]]]:
    reported: list[tuple[str, str]] = []
    slot = Slot(slot_id=uuid4(), kind="model", key=f"models/{uuid4()}/{uuid4()}/model.safetensors")
    ctx = JobCtx(
        root=tmp,
        job_id=job,
        attempt=2,
        prefix=prefix or f"checkpoints/{job}",
        slots={"model": slot},
        resume=resume,
        report=lambda k, c: reported.append((k, c)),
        lost=lambda: False,
        wait=lambda _s: False,
    )
    return ctx, reported


def test_checkpoint_is_written_under_the_job_prefix_and_reported(tmp_path: Path) -> None:
    job = uuid4()
    ctx, reported = _ctx(tmp_path, job)
    ctx.checkpoint("shard0.safetensors", b"state")
    key, checksum = reported[0]
    assert key == f"checkpoints/{job}/2_shard0.safetensors" and checksum == hashlib.sha256(b"state").hexdigest()
    assert (tmp_path / key).read_bytes() == b"state"


def test_poisoned_prefix_and_names_are_rejected(tmp_path: Path) -> None:
    job = uuid4()
    with pytest.raises(InvalidResultError):
        _ctx(tmp_path, job, prefix=f"checkpoints/{uuid4()}")
    ctx, _ = _ctx(tmp_path, job)
    for bad in ("../x", "A.bin", "a/b", ""):
        with pytest.raises(InvalidResultError):
            ctx.checkpoint(bad, b"x")


def test_resume_verifies_checksum_and_lineage(tmp_path: Path) -> None:
    job = uuid4()
    ctx, reported = _ctx(tmp_path, job)
    ctx.checkpoint("s.bin", b"good")
    key, checksum = reported[0]
    assert _ctx(tmp_path, job, Checkpoint(uri=key, checksum=checksum))[0].resume_state() == b"good"
    with pytest.raises(ArtifactCorruptError):
        _ctx(tmp_path, job, Checkpoint(uri=key, checksum="0" * 64))[0].resume_state()
    other = f"checkpoints/{uuid4()}/1_s.bin"
    with pytest.raises(InvalidResultError):
        _ctx(tmp_path, job, Checkpoint(uri=other, checksum=checksum))[0].resume_state()


def test_output_goes_only_to_the_server_allocated_slot(tmp_path: Path) -> None:
    ctx, _ = _ctx(tmp_path, uuid4())
    art = ctx.write_output("model", b"weights")
    assert art["checksum"] == hashlib.sha256(b"weights").hexdigest() and art["size_bytes"] == 7
    with pytest.raises(InvalidResultError):
        ctx.write_output("strategy_state", b"x")


def test_plan_slot_replay_must_be_identical(tmp_path: Path) -> None:
    job = uuid4()
    slot = Slot(slot_id=uuid4(), kind="model", key=f"models/{uuid4()}/{uuid4()}/model.safetensors")
    ctx = JobCtx(
        root=tmp_path,
        job_id=job,
        attempt=2,
        prefix=f"checkpoints/{job}",
        slots={"model": slot},
        resume=None,
        report=lambda _k, _c: None,
        lost=lambda: False,
        wait=lambda _s: False,
    )
    ctx.adopt_slots([slot])
    changed = Slot(slot_id=uuid4(), kind="model", key=f"models/{uuid4()}/{uuid4()}/model.safetensors")
    with pytest.raises(InvalidResultError):
        ctx.adopt_slots([changed])
