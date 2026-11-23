from __future__ import annotations

import hashlib
import json
import secrets
import threading
from pathlib import Path
from typing import Any
from uuid import UUID, uuid4

import httpx
import numpy as np
import pytest
from pydantic import SecretStr
from safetensors.numpy import load, save

from lethe_worker.capabilities import Capabilities
from lethe_worker.checkpoint import write_atomic
from lethe_worker.client import ApiError, Client, StaleAttemptError, UnauthorizedError
from lethe_worker.config import WorkerConfig
from lethe_worker.errors import InvalidResultError
from lethe_worker.models import Claim
from lethe_worker.runner import Heartbeat, Runner, sanitize
from lethe_worker.train import train

CAPS = Capabilities(False, 0, None)


def dataset(seed: int = 0, n: int = 200) -> bytes:
    rng = np.random.default_rng(seed)  # synthetic, generated at test time (SEC-DATA-12)
    x = np.vstack([rng.normal(-2, 1, (n // 2, 4)), rng.normal(2, 1, (n // 2, 4))]).astype(np.float32)
    y = np.array([0] * (n // 2) + [1] * (n // 2), dtype=np.int64)
    return save({"X": x, "y": y})


def test_train_learns_and_emits_safetensors() -> None:
    model, m = train(dataset(), seed=1, max_iter=100)
    t = load(model)
    assert set(t) == {"coef", "intercept", "classes"} and m["train_accuracy"] > 0.95


@pytest.mark.parametrize(
    "bad",
    [
        b"not safetensors",
        save({"X": np.zeros((4, 2), np.float64), "y": np.array([0, 1, 0, 1], np.int64)}),
        save({"X": np.full((4, 2), np.nan, np.float32), "y": np.array([0, 1, 0, 1], np.int64)}),
        save({"X": np.zeros((4, 2), np.float32), "y": np.zeros(4, np.int64)}),
        save({"X": np.zeros((4, 2), np.float32)}),
    ],
)
def test_train_rejects_bad_datasets(bad: bytes) -> None:
    with pytest.raises(InvalidResultError):
        train(bad, seed=1, max_iter=10)


class FakeClient:
    def __init__(self, claim: Claim | None, stale_on_beat: bool = False) -> None:
        self.claim_obj, self.stale = claim, stale_on_beat
        self.completed: list[dict[str, Any]] = []
        self.failed: list[tuple[str, str]] = []
        self.beats = 0

    def claim(self, caps: dict[str, object], wait_ms: int) -> Claim | None:
        c, self.claim_obj = self.claim_obj, None
        return c

    def heartbeat(self, job: UUID, attempt: int, elapsed_ms: int, checkpoint: tuple[str, str] | None = None) -> None:
        del job, attempt, elapsed_ms, checkpoint
        self.beats += 1
        if self.stale:
            raise StaleAttemptError

    def complete(self, job: UUID, body: dict[str, Any]) -> None:
        self.completed.append(body)

    def fail(self, job: UUID, attempt: int, code: str, message: str) -> None:
        self.failed.append((code, message))


def cfg(tmp: Path) -> WorkerConfig:
    return WorkerConfig(
        api_url="http://127.0.0.1:1",
        token=SecretStr("lw_" + "a" * 64),
        workdir_root=tmp / "work",
        artifact_root=tmp / "art",
        insecure_local=True,
    )


def make_claim(
    tmp: Path,
    data: bytes,
    *,
    ds_key: str | None = None,
    checksum: str | None = None,
    slot_key: str | None = None,
    kind: str = "train",
    version: str = "train.v1",
) -> tuple[Claim, str]:
    job, ds, slot = uuid4(), uuid4(), uuid4()
    key = ds_key or f"datasets/{ds}/{uuid4()}/data.safetensors"
    if ds_key is None:
        write_atomic(tmp / "art", key, data)
    skey = slot_key or f"models/{uuid4()}/{slot}/model.safetensors"
    spec = {
        "kind": kind,
        "model_id": str(uuid4()),
        "dataset_version_id": str(uuid4()),
        "dataset": {
            "key": key,
            "checksum": checksum or hashlib.sha256(data).hexdigest(),
            "size_bytes": len(data),
        },
        "slots": [{"slot_id": str(slot), "kind": "model", "key": skey}],
        "checkpoint_prefix": f"checkpoints/{job}",
        "params": {"seed": 1, "max_iter": 50},
    }
    claim = Claim.model_validate_json(
        json.dumps(
            {
                "job_id": str(job),
                "attempt": 1,
                "type": "train",
                "job_spec": spec,
                "job_spec_schema_version": version,
                "required_hardware": "cpu",
                "max_runtime_ms": 1000,
            }
        )
    )
    return claim, skey


def run(tmp: Path, fc: FakeClient) -> None:
    (tmp / "work").mkdir(exist_ok=True)
    assert Runner(cfg(tmp), fc, CAPS, heartbeat_s=3600).run_once()  # type: ignore[arg-type]


def test_happy_path_reports_real_checksum_and_cleans_workdir(tmp_path: Path) -> None:
    claim, skey = make_claim(tmp_path, dataset())
    fc = FakeClient(claim)
    run(tmp_path, fc)
    assert not fc.failed and len(fc.completed) == 1
    art = fc.completed[0]["artifacts"][0]
    on_disk = (tmp_path / "art" / skey).read_bytes()
    assert art["checksum"] == hashlib.sha256(on_disk).hexdigest() and art["size_bytes"] == len(on_disk)
    assert fc.completed[0]["attempt"] == 1 and list((tmp_path / "work").iterdir()) == []


def test_corrupt_dataset_fails_artifact_corrupt_before_parsing(tmp_path: Path) -> None:
    claim, _ = make_claim(tmp_path, dataset(), checksum="0" * 64)
    fc = FakeClient(claim)
    run(tmp_path, fc)
    assert fc.failed == [("artifact_corrupt", sanitize("artifact_corrupt"))] and not fc.completed


@pytest.mark.parametrize(
    "kw",
    [
        {"ds_key": "datasets/../../etc/passwd"},
        {"slot_key": "models/../x"},
        {"slot_key": "checkpoints/x/model"},
    ],
)
def test_escaping_keys_fail_invalid_result(tmp_path: Path, kw: dict[str, str]) -> None:
    claim, _ = make_claim(tmp_path, dataset(), **kw)
    fc = FakeClient(claim)
    run(tmp_path, fc)
    assert [c for c, _ in fc.failed] == ["invalid_result"] and not fc.completed


def test_unknown_spec_version_is_unsupported(tmp_path: Path) -> None:
    claim, _ = make_claim(tmp_path, dataset(), version="train.v9")
    fc = FakeClient(claim)
    run(tmp_path, fc)
    assert [c for c, _ in fc.failed] == ["unsupported"]


def test_lost_lease_abandons_without_complete_or_fail(tmp_path: Path) -> None:
    claim, _ = make_claim(tmp_path, dataset())
    fc = FakeClient(claim, stale_on_beat=True)
    hb = Heartbeat(fc, claim, 3600)  # type: ignore[arg-type]
    hb.beat()
    assert hb.lost.is_set()

    # the runner path: a stale answer to complete is swallowed, nothing else is sent
    class Stale(FakeClient):
        def complete(self, job: UUID, body: dict[str, Any]) -> None:
            raise StaleAttemptError

    fc2 = Stale(make_claim(tmp_path, dataset())[0])
    run(tmp_path, fc2)
    assert not fc2.failed


def test_failure_messages_are_value_free() -> None:
    for code in ("artifact_corrupt", "invalid_result", "unsupported", "internal"):
        assert "/" not in sanitize(code) and len(sanitize(code)) < 64


def _client(handler: Any) -> Client:
    return Client(cfg(Path("/nonexistent")), transport=httpx.MockTransport(handler))


def test_client_maps_statuses_and_never_follows_redirects() -> None:
    jid = uuid4()

    def h(req: httpx.Request) -> httpx.Response:
        assert req.headers["authorization"].startswith("Bearer lw_")
        if req.url.path.endswith("/heartbeat"):
            return httpx.Response(409, json={"code": "stale_attempt"})
        if req.url.path.endswith("/claim"):
            return httpx.Response(401, json={"code": "unauthorized"})
        return httpx.Response(302, headers={"location": "http://evil.example/"})

    c = _client(h)
    with pytest.raises(StaleAttemptError):
        c.heartbeat(jid, 1, 0)
    with pytest.raises(UnauthorizedError):
        c.claim({}, 0)
    with pytest.raises(ApiError):
        c.fail(jid, 1, "internal", "x")


def test_claim_204_is_none_and_token_not_in_repr() -> None:
    def _handler(_request: httpx.Request) -> httpx.Response:
        return httpx.Response(204)

    c = _client(_handler)
    assert c.claim({"cuda_available": False, "gpu_count": 0, "total_vram_mb": None}, 0) is None
    assert "lw_" not in repr(cfg(Path("/x")))


def test_plan_response_is_strictly_typed() -> None:
    slot_id = uuid4()

    def valid(_request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            200,
            json={"slots": [{"slot_id": str(slot_id), "kind": "model", "key": "models/a/model.safetensors"}]},
        )

    assert _client(valid).plan(uuid4(), 1, "sisa_unlearn", ["model"], {"forgotten": 1})[0].slot_id == slot_id

    def extra(_request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, json={"slots": [], "unexpected": True})

    with pytest.raises(ValueError):
        _client(extra).plan(uuid4(), 1, "sisa_unlearn", ["model"], {"forgotten": 1})


def test_heartbeat_thread_stops_cleanly(tmp_path: Path) -> None:
    claim, _ = make_claim(tmp_path, dataset())
    fc = FakeClient(claim)
    before = threading.active_count()
    with Heartbeat(fc, claim, 3600):  # type: ignore[arg-type]
        pass
    assert threading.active_count() <= before and secrets.token_hex(1)
