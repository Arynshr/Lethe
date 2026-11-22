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
from lethe_worker.client import ApiError, Client, PlanDeniedError, StaleAttemptError, UnauthorizedError
from lethe_worker.config import WorkerConfig
from lethe_worker.ctx import JobCtx
from lethe_worker.datareader import MAX_REQUEST_IDS, DataReader, parse_id_list
from lethe_worker.errors import LetheError
from lethe_worker.evaluation import evaluate
from lethe_worker.models import Claim, EvaluateSpec, StrategySpec, TrainSpec, UnlearnSpec
from lethe_worker.strategies import Strategy, StrategyKey
from lethe_worker.train import fit
from lethe_worker.uri import validate_key

MAX_MODEL_BYTES = 64 << 20
MAX_IDLIST_BYTES = 32 << 20

log = logging.getLogger("lethe.worker")
HEARTBEAT_S = 30.0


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
        except PlanDeniedError:  # the server already ended the job and repair; nothing to report
            _evt("job.plan_denied", job_id=str(claim.job_id), attempt=claim.attempt)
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
        if claim.type == "unlearn" and claim.job_spec_schema_version == "sisa_unlearn.v1":
            if hb is None:
                raise LetheError("unsupported", "repair jobs need a live lease", retryable=False)
            return self._execute_unlearn(claim, hb)
        if claim.type == "evaluate" and claim.job_spec_schema_version == "evaluate.v1":
            if hb is None:
                raise LetheError("unsupported", "repair jobs need a live lease", retryable=False)
            return self._execute_evaluate(claim, hb)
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

        def read_input(key: str, checksum: str, max_bytes: int) -> bytes:
            validate_key(key, "datasets", "models")
            return read_verified(root, key, checksum, max_bytes)

        rows = DataReader(read_input).read(
            spec.dataset.model_dump(mode="json"),
            spec.dataset.exclusion.model_dump() if spec.dataset.exclusion else None,
        )
        model, metrics = fit(rows.x, rows.y, seed=spec.params.seed, max_iter=spec.params.max_iter)
        w = write_atomic(root, slot.key, model)
        return {
            "attempt": claim.attempt,
            "path_taken": "train",
            "metrics": metrics,
            "artifacts": [{"slot_id": str(slot.slot_id), "checksum": w.checksum, "size_bytes": w.size_bytes}],
        }

    def _ctx(self, claim: Claim, prefix: str, slots: Mapping[str, Any], hb: Heartbeat | None) -> JobCtx:
        return JobCtx(
            root=self._cfg.artifact_root,
            job_id=claim.job_id,
            attempt=claim.attempt,
            prefix=prefix,
            slots=slots,
            resume=claim.checkpoint,
            report=hb.report_checkpoint if hb else (lambda _k, _c: None),
            lost=hb.lost.is_set if hb else (lambda: False),
            wait=hb.lost.wait if hb else (lambda _t: False),
        )

    def _execute_unlearn(self, claim: Claim, hb: Heartbeat) -> dict[str, Any]:
        """classify (DataReader) → plan (server policy) → execute (strategy) → complete with exclusion verification."""
        try:
            spec = UnlearnSpec.model_validate_json(json.dumps(claim.job_spec))
        except ValidationError as e:
            raise LetheError("unsupported", "unsupported spec", retryable=False) from e
        strategy = self._strategies.get((spec.strategy.name, spec.strategy.version))
        if strategy is None:
            raise LetheError("unsupported", "strategy not installed on this worker", retryable=False)
        ctx = self._ctx(claim, spec.checkpoint_prefix, {s.kind: s for s in spec.slots}, hb)
        requested = parse_id_list(
            ctx.read_input(spec.id_list.key, spec.id_list.checksum, MAX_IDLIST_BYTES, "repairs"), MAX_REQUEST_IDS
        )
        ds = spec.dataset.model_dump(mode="json")
        cls = ctx.reader.classify(ds, ds.get("exclusion"), requested)
        del requested  # sample IDs live only as long as needed (SEC-DATA-10)
        proposal = strategy.plan(dict(claim.job_spec), ctx)
        path = str(proposal["path_taken"])
        slots = self._client.plan(
            claim.job_id, claim.attempt, path, [str(a["kind"]) for a in proposal["artifacts"]], cls.counts()
        )
        ctx.adopt_slots(slots)
        ctx.classification = cls
        out = strategy.execute(dict(claim.job_spec), ctx)
        return {
            "attempt": claim.attempt,
            "path_taken": out["path_taken"],
            "metrics": out["metrics"],
            "artifacts": out["artifacts"],
            "exclusion_superset_verified": cls.superset_verified(),
        }

    def _execute_evaluate(self, claim: Claim, hb: Heartbeat) -> dict[str, Any]:
        try:
            spec = EvaluateSpec.model_validate_json(json.dumps(claim.job_spec))
        except ValidationError as e:
            raise LetheError("unsupported", "unsupported spec", retryable=False) from e
        ctx = self._ctx(claim, spec.checkpoint_prefix, {}, hb)
        ds = spec.dataset.model_dump(mode="json")
        retained = ctx.reader.read(ds, spec.candidate_exclusion.model_dump())
        forgotten = ctx.reader.read_forgotten(ds, spec.id_list.model_dump())
        base = ctx.read_input(spec.base_model.key, spec.base_model.checksum, MAX_MODEL_BYTES, "models")
        cand = ctx.read_input(spec.candidate_model.key, spec.candidate_model.checksum, MAX_MODEL_BYTES, "models")
        return {
            "attempt": claim.attempt,
            "path_taken": "evaluate",
            "metrics": evaluate(base, cand, retained, forgotten, spec.seed),
            "artifacts": [],
        }

    def _execute_strategy(self, claim: Claim, hb: Heartbeat) -> dict[str, Any]:
        try:
            spec = StrategySpec.model_validate_json(json.dumps(claim.job_spec))
        except ValidationError as e:
            raise LetheError("unsupported", "unsupported spec", retryable=False) from e
        strategy = self._strategies.get((spec.strategy.name, spec.strategy.version))
        if strategy is None:
            raise LetheError("unsupported", "strategy not installed on this worker", retryable=False)
        ctx = self._ctx(claim, spec.checkpoint_prefix, {s.kind: s for s in spec.slots}, hb)
        out = strategy.execute(dict(claim.job_spec), ctx)
        return {
            "attempt": claim.attempt,
            "path_taken": out["path_taken"],
            "metrics": out["metrics"],
            "artifacts": out["artifacts"],
        }
