"""Worker loop: claim → heartbeat → execute → complete|fail, always fenced by `attempt`.

Failure policy: stale/cancelled → abandon silently; 401 → exit; anything else → sanitized /fail.
"""

from __future__ import annotations

import json
import logging
import shutil
import threading
import time
from collections.abc import Callable, Mapping
from typing import Any

from pydantic import ValidationError

from lethe_worker.capabilities import Capabilities
from lethe_worker.checkpoint import read_verified, write_atomic
from lethe_worker.client import ApiError, Client, StaleAttemptError, UnauthorizedError
from lethe_worker.config import WorkerConfig
from lethe_worker.ctx import JobCtx
from lethe_worker.errors import LetheError
from lethe_worker.models import Claim, StrategySpec, TrainSpec
from lethe_worker.strategies import Strategy, StrategyKey
from lethe_worker.train import train
from lethe_worker.uri import validate_key

log = logging.getLogger("lethe.worker")
HEARTBEAT_S = 30.0
MAX_DATASET_BYTES = 256 << 20


def _evt(event: str, **fields: object) -> None:
    log.info(event, extra={"fields": fields})


def sanitize(code: str) -> str:
    """Fixed, value-free failure text: no paths, IDs or data values reach /fail (SEC-RUN-11)."""
    return {
        "artifact_corrupt": "artifact checksum mismatch",
        "invalid_result": "job input or result invalid",
        "unsupported": "unsupported job or spec version",
    }.get(code, "internal worker error")


class Heartbeat:
    """Sends monotonic elapsed deltas every 30 s; records loss of the lease."""

    def __init__(self, client: Client, claim: Claim, interval: float = HEARTBEAT_S) -> None:
        self._c, self._claim, self._interval = client, claim, interval
        self._t0 = time.monotonic()
        self._stop = threading.Event()
        self.lost = threading.Event()
        self._cp: tuple[str, str] | None = None  # latest reported checkpoint; resent on every beat
        self._thread = threading.Thread(target=self._loop, daemon=True)

    def beat(self) -> None:
        try:
            self._c.heartbeat(
                self._claim.job_id, self._claim.attempt, int((time.monotonic() - self._t0) * 1000), self._cp
            )
        except StaleAttemptError:
            self.lost.set()
        except ApiError:
            pass  # transient; the next beat retries, the control plane decides staleness

    def report_checkpoint(self, key: str, checksum: str) -> None:
        """Report immediately so a crash right after still resumes from this checkpoint."""
        self._cp = (key, checksum)
        self.beat()

    def _loop(self) -> None:
        while not self._stop.wait(self._interval):
            self.beat()

    def __enter__(self) -> Heartbeat:
        self._thread.start()
        return self

    def __exit__(self, *_: object) -> None:
        self._stop.set()
        self._thread.join(timeout=5)


class Runner:
    def __init__(
        self,
        cfg: WorkerConfig,
        client: Client,
        caps: Capabilities,
        heartbeat_s: float = HEARTBEAT_S,
        wait_ms: int = 20000,
        strategies: Mapping[StrategyKey, Strategy] | None = None,
    ) -> None:
        self._strategies: dict[StrategyKey, Strategy] = dict(strategies or {})
        self._cfg, self._client, self._caps = cfg, client, caps
        self._hb_s, self._wait_ms = heartbeat_s, wait_ms
        self.stop = threading.Event()  # set by SIGTERM: finish the current job, claim nothing new

    def run_forever(self, idle: Callable[[float], None] = time.sleep) -> int:
        while not self.stop.is_set():
            try:
                if not self.run_once():
                    continue
            except UnauthorizedError:
                _evt("worker.auth_rejected", code="unauthorized")
                return 1
            except ApiError as e:
                _evt("worker.api_error", code=e.code, status=e.status)
                idle(2.0)
        return 0

    def run_once(self) -> bool:
        """Claim and process at most one job; False means nothing was claimed."""
        claim = self._client.claim(self._caps.as_wire(), self._wait_ms)
        if claim is None:
            return False
        _evt("job.started", job_id=str(claim.job_id), attempt=claim.attempt)
        workdir = self._cfg.workdir_root / str(claim.job_id)
        workdir.mkdir(mode=0o700, parents=True, exist_ok=False)
        try:
            with Heartbeat(self._client, claim, self._hb_s) as hb:
                self._process(claim, hb)
        finally:
            shutil.rmtree(workdir, ignore_errors=True)
        return True

    def _process(self, claim: Claim, hb: Heartbeat) -> None:
        try:
            body = self._execute(claim, hb)
            if hb.lost.is_set():
                _evt("job.abandoned", job_id=str(claim.job_id), attempt=claim.attempt)
                return
            self._client.complete(claim.job_id, body)
            _evt("job.completed", job_id=str(claim.job_id), attempt=claim.attempt)
        except (StaleAttemptError, InterruptedError):
            _evt("job.abandoned", job_id=str(claim.job_id), attempt=claim.attempt)
        except LetheError as e:
            self._fail(
                claim,
                e.code if e.code in ("artifact_corrupt", "invalid_result", "unsupported") else "internal",
            )
        except ValueError:  # plugin/input contract violation (incl. StrategyInputError)
            self._fail(claim, "invalid_result")
        except Exception:  # noqa: BLE001 - never leak exception text; report a fixed message
            self._fail(claim, "internal")

    def _fail(self, claim: Claim, code: str) -> None:
        _evt("job.failed", job_id=str(claim.job_id), attempt=claim.attempt, code=code)
        try:
            self._client.fail(claim.job_id, claim.attempt, code, sanitize(code))
        except StaleAttemptError:
            pass

    def _execute(self, claim: Claim, hb: Heartbeat | None = None) -> dict[str, Any]:
        if claim.type == "train" and claim.job_spec_schema_version == "sisa_train.v1":
            if hb is None:
                raise LetheError("unsupported", "strategy jobs need a live lease", retryable=False)
            return self._execute_strategy(claim, hb)
        if claim.type != "train" or claim.job_spec_schema_version != "train.v1":
            raise LetheError("unsupported", "unsupported job", retryable=False)
        try:
            spec = TrainSpec.model_validate_json(json.dumps(claim.job_spec))
        except ValidationError as e:
            raise LetheError("unsupported", "unsupported spec", retryable=False) from e
        root = self._cfg.artifact_root
        validate_key(spec.dataset.key, "datasets")
        slot = spec.slots[0]
        validate_key(slot.key, "models")
        data = read_verified(
            root, spec.dataset.key, spec.dataset.checksum, MAX_DATASET_BYTES
        )  # checksum BEFORE parsing
        model, metrics = train(data, seed=spec.params.seed, max_iter=spec.params.max_iter)
        w = write_atomic(root, slot.key, model)
        return {
            "attempt": claim.attempt,
            "path_taken": "train",
            "metrics": metrics,
            "artifacts": [{"slot_id": str(slot.slot_id), "checksum": w.checksum, "size_bytes": w.size_bytes}],
        }

    def _execute_strategy(self, claim: Claim, hb: Heartbeat) -> dict[str, Any]:
        try:
            spec = StrategySpec.model_validate_json(json.dumps(claim.job_spec))
        except ValidationError as e:
            raise LetheError("unsupported", "unsupported spec", retryable=False) from e
        strategy = self._strategies.get((spec.strategy.name, spec.strategy.version))
        if strategy is None:
            raise LetheError("unsupported", "strategy not installed on this worker", retryable=False)
        ctx = JobCtx(
            root=self._cfg.artifact_root,
            job_id=claim.job_id,
            attempt=claim.attempt,
            prefix=spec.checkpoint_prefix,
            slots={s.kind: s for s in spec.slots},
            resume=claim.checkpoint,
            report=hb.report_checkpoint,
            lost=hb.lost.is_set,
            wait=hb.lost.wait,
        )
        out = strategy.execute(dict(claim.job_spec), ctx)
        return {
            "attempt": claim.attempt,
            "path_taken": out["path_taken"],
            "metrics": out["metrics"],
            "artifacts": out["artifacts"],
        }
