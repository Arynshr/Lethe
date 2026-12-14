"""Worker loop: claim → heartbeat → execute → complete|fail, always fenced by `attempt`.

Failure policy: stale/cancelled → abandon silently; 401 → exit; anything else → sanitized /fail.
"""

from __future__ import annotations

import json
import logging
import re
import shutil
import threading
import time
from collections.abc import Callable, Mapping
from pathlib import Path
from typing import Any

import numpy as np
from pydantic import ValidationError

from lethe_worker.capabilities import Capabilities
from lethe_worker.checkpoint import write_atomic
from lethe_worker.client import ApiError, Client, PlanDeniedError, StaleAttemptError, UnauthorizedError
from lethe_worker.config import WorkerConfig
from lethe_worker.ctx import JobCtx
from lethe_worker.datareader import Rows, parse_id_list
from lethe_worker.drift import bounded, ks_drift, labelled_comparison, load_batch_xy
from lethe_worker.errors import LetheError
from lethe_worker.evaluation import baseline, candidate_evaluation, evaluate, influence_precheck
from lethe_worker.models import (
    Claim,
    DriftSpec,
    EvaluateSpec,
    EvaluateSpecV2,
    StrategySpec,
    TrainSpec,
    TrainSpecV2,
    UnlearnSpec,
)
from lethe_worker.parquet_data import validate as validate_parquet
from lethe_worker.strategies import Strategy, StrategyKey
from lethe_worker.templates import Params as TemplateParams
from lethe_worker.templates import probabilities
from lethe_worker.templates import train as train_template
from lethe_worker.train import fit
from lethe_worker.uri import validate_key

MAX_MODEL_BYTES = 64 << 20
MAX_BATCH_BYTES = 64 << 20
MAX_IDLIST_BYTES = 32 << 20

log = logging.getLogger("lethe.worker")
_WORKDIR_NAME = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}-[0-9]{1,9}$")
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
        self._sweep_workdirs()  # a SIGKILL leaves per-attempt directories behind; this process owns its root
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
            except Exception:  # noqa: BLE001 - one bad job must never take the service down; the lease expires and retries
                _evt("worker.loop_error", code="internal")
                idle(2.0)
        return 0

    def _workdir(self, claim: Claim) -> Path:
        """Per (job, attempt): a reclaimed job always gets a fresh attempt number, so leftovers can never collide."""
        return self._cfg.workdir_root / f"{claim.job_id}-{claim.attempt}"

    def _sweep_workdirs(self) -> None:
        root = self._cfg.workdir_root
        if not root.is_dir():
            return
        for p in root.iterdir():
            if _WORKDIR_NAME.match(p.name) and p.is_dir() and not p.is_symlink():
                shutil.rmtree(p, ignore_errors=True)

    def run_once(self) -> bool:
        """Claim and process at most one job; False means nothing was claimed."""
        claim = self._client.claim(self._caps.as_wire(), self._wait_ms)
        if claim is None:
            return False
        _evt("job.started", job_id=str(claim.job_id), attempt=claim.attempt)
        workdir = self._workdir(claim)
        try:
            workdir.mkdir(mode=0o700, parents=True, exist_ok=False)
            with Heartbeat(self._client, claim, self._hb_s) as hb:
                self._process(claim, hb)
        except OSError:  # the workdir could not be prepared: report it so the server retries, never crash the loop
            self._fail(claim, "internal")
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
        if claim.type == "train" and claim.job_spec_schema_version == "train.v2":
            return self._execute_template_train(claim, hb)
        if claim.type == "train" and claim.job_spec_schema_version == "sisa_train.v1":
            if hb is None:
                raise LetheError("unsupported", "strategy jobs need a live lease", retryable=False)
            return self._execute_strategy(claim, hb)
        if claim.type == "unlearn" and claim.job_spec_schema_version in ("sisa_unlearn.v1", "unlearn.v2"):
            if hb is None:
                raise LetheError("unsupported", "repair jobs need a live lease", retryable=False)
            return self._execute_unlearn(claim, hb)
        if claim.type == "evaluate" and claim.job_spec_schema_version == "evaluate.v1":
            if hb is None:
                raise LetheError("unsupported", "repair jobs need a live lease", retryable=False)
            return self._execute_evaluate(claim, hb)
        if claim.type == "evaluate" and claim.job_spec_schema_version == "evaluate.v2":
            if hb is None:
                raise LetheError("unsupported", "evaluation jobs need a live lease", retryable=False)
            return self._execute_evaluate_v2(claim, hb)
        if claim.type == "drift_check" and claim.job_spec_schema_version in ("drift_check.v1", "drift_check.v2"):
            if hb is None:
                raise LetheError("unsupported", "drift jobs need a live lease", retryable=False)
            return self._execute_drift(claim, hb)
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
        ctx = self._ctx(claim, spec.checkpoint_prefix, {s.kind: s for s in spec.slots}, hb)
        rows = ctx.read_dataset(spec.dataset.model_dump(mode="json"))  # DataReader: exclusion always applied
        model, metrics = fit(rows.x, rows.y, seed=spec.params.seed, max_iter=spec.params.max_iter)
        w = write_atomic(root, slot.key, model)
        return {
            "attempt": claim.attempt,
            "path_taken": "train",
            "metrics": metrics,
            "artifacts": [{"slot_id": str(slot.slot_id), "checksum": w.checksum, "size_bytes": w.size_bytes}],
        }

    def _execute_template_train(self, claim: Claim, hb: Heartbeat | None) -> dict[str, Any]:
        try:
            spec = TrainSpecV2.model_validate_json(json.dumps(claim.job_spec))
        except ValidationError as e:
            raise LetheError("unsupported", "unsupported spec", retryable=False) from e
        if spec.training_mode != "standard":
            raise LetheError("unsupported", "training mode needs its installed strategy", retryable=False)
        slot = spec.slots[0]
        validate_key(slot.key, "models")
        ctx = self._ctx(claim, spec.checkpoint_prefix, {slot.kind: slot}, hb)
        rows = ctx.read_dataset(spec.dataset.model_dump(mode="json"))
        p = spec.parameters
        model, metrics = train_template(
            spec.template.name,
            rows.x,
            rows.y,
            TemplateParams(
                epochs=p.epochs,
                batch_size=p.batch_size,
                learning_rate=p.learning_rate,
                l2=p.l2,
                seed=p.seed,
                hidden_units=p.hidden_units or 32,
            ),
        )
        written = write_atomic(self._cfg.artifact_root, slot.key, model)
        return {
            "attempt": claim.attempt,
            "path_taken": "template_train",
            "metrics": metrics,
            "artifacts": [
                {"slot_id": str(slot.slot_id), "checksum": written.checksum, "size_bytes": written.size_bytes}
            ],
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
        requested = parse_id_list(ctx.read_input(spec.id_list.key, spec.id_list.checksum, MAX_IDLIST_BYTES, "repairs"))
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

    def _execute_drift(self, claim: Claim, hb: Heartbeat) -> dict[str, Any]:
        try:
            spec = DriftSpec.model_validate_json(json.dumps(claim.job_spec))
        except ValidationError as e:
            raise LetheError("unsupported", "unsupported spec", retryable=False) from e
        ctx = self._ctx(claim, spec.checkpoint_prefix, {}, hb)
        ds = spec.dataset.model_dump(mode="json")
        reference = ctx.reader.read(ds, ds.get("exclusion"))  # DataReader: exclusion always applied
        batch, labels = load_batch_xy(ctx.read_input(spec.batch.key, spec.batch.checksum, MAX_BATCH_BYTES, "drift"))
        res = ks_drift(bounded(reference.x), bounded(batch), alpha=spec.alpha)
        metrics: dict[str, float] = {
            "drift_score": res.score,
            "drift_p_value": res.p_value,
        }  # the server derives `triggered`
        if labels is not None and spec.current_model is not None and spec.seed is not None:
            current = probabilities(
                ctx.read_input(spec.current_model.key, spec.current_model.checksum, MAX_MODEL_BYTES, "models"), batch
            )
            rollback = None
            if spec.rollback_model is not None:
                rollback_bytes = ctx.read_input(
                    spec.rollback_model.key, spec.rollback_model.checksum, MAX_MODEL_BYTES, "models"
                )
                rollback = probabilities(rollback_bytes, batch)
            metrics.update(
                labelled_comparison(
                    current,
                    rollback,
                    labels,
                    seed=spec.seed,
                    samples=spec.bootstrap_b or 1000,
                    confidence=spec.confidence or 0.95,
                )
            )
        return {"attempt": claim.attempt, "path_taken": "drift_check", "metrics": metrics, "artifacts": []}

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

    def _execute_evaluate_v2(self, claim: Claim, hb: Heartbeat) -> dict[str, Any]:
        try:
            spec = EvaluateSpecV2.model_validate_json(json.dumps(claim.job_spec))
        except ValidationError as e:
            raise LetheError("unsupported", "unsupported spec", retryable=False) from e
        ctx = self._ctx(claim, spec.checkpoint_prefix, {}, hb)
        if spec.evaluation_kind != "dataset_validation":
            if spec.evaluation_kind == "baseline":
                if spec.base_model is None or spec.profile is None:
                    raise LetheError("unsupported", "baseline inputs are missing", retryable=False)
                dataset = spec.dataset.model_dump(mode="json")
                exclusion = dataset.get("exclusion")
                model = ctx.read_input(spec.base_model.key, spec.base_model.checksum, MAX_MODEL_BYTES, "models")
                metrics = baseline(
                    model,
                    {
                        "val": ctx.reader.read_split(dataset, "val", exclusion),
                        "test": ctx.reader.read_split(dataset, "test", exclusion),
                    },
                    seed=spec.seed,
                    bootstrap_b=spec.profile.bootstrap_b,
                    confidence=spec.profile.confidence,
                )
                return {
                    "attempt": claim.attempt,
                    "path_taken": "baseline",
                    "metrics": metrics,
                    "artifacts": [],
                }
            if spec.evaluation_kind == "influence_precheck":
                if spec.base_model is None or spec.id_list is None or spec.profile is None:
                    raise LetheError("unsupported", "precheck inputs are missing", retryable=False)
                dataset = spec.dataset.model_dump(mode="json")
                requested = parse_id_list(
                    ctx.read_input(spec.id_list.key, spec.id_list.checksum, MAX_IDLIST_BYTES, "repairs"),
                    10_000,
                )
                classification = ctx.reader.classify(dataset, dataset.get("exclusion"), requested)
                metrics: dict[str, float] = {
                    "counts.submitted": float(len(requested)),
                    "counts.matched": float(len(requested) - classification.unknown),
                    "counts.in_train": float(len(classification.forgotten_pos)),
                    "counts.unknown": float(classification.unknown),
                    "counts.already_forgotten": float(classification.already_forgotten),
                }
                if len(classification.forgotten_pos):
                    train = ctx.reader.read(dataset, dataset.get("exclusion"))
                    forget_mask = np.isin(train.pos, classification.forgotten_pos)
                    retained_pos = np.flatnonzero(~forget_mask)
                    rng = np.random.default_rng(spec.seed)
                    retained_pos = np.sort(
                        rng.permutation(retained_pos)[: min(spec.profile.retain_sample, len(retained_pos))]
                    )
                    forgotten = Rows(
                        train.x[forget_mask], train.y[forget_mask], train.pos[forget_mask], train.n_original
                    )
                    retained = Rows(
                        train.x[retained_pos], train.y[retained_pos], train.pos[retained_pos], train.n_original
                    )
                    holdout = ctx.reader.read_split(dataset, "test", dataset.get("exclusion"))
                    probe = None
                    if spec.backdoor_probe is not None:
                        if len(spec.backdoor_probe.feature_indices) != len(spec.backdoor_probe.values):
                            raise LetheError("invalid_result", "probe shape is invalid", retryable=False)
                        probe = (
                            spec.backdoor_probe.feature_indices,
                            spec.backdoor_probe.values,
                            spec.backdoor_probe.target_class,
                        )
                    base = ctx.read_input(spec.base_model.key, spec.base_model.checksum, MAX_MODEL_BYTES, "models")
                    reference_rows = Rows(
                        train.x[~forget_mask], train.y[~forget_mask], train.pos[~forget_mask], train.n_original
                    )
                    reference_params = None
                    if spec.template is not None and spec.parameters is not None:
                        p = spec.parameters
                        reference_params = TemplateParams(
                            epochs=p.epochs,
                            batch_size=p.batch_size,
                            learning_rate=p.learning_rate,
                            l2=p.l2,
                            seed=p.seed,
                            hidden_units=p.hidden_units or 32,
                        )
                    metrics.update(
                        influence_precheck(
                            base,
                            forgotten,
                            retained,
                            holdout,
                            seed=spec.seed,
                            bootstrap_b=spec.profile.bootstrap_b,
                            confidence=spec.profile.confidence,
                            probe=probe,
                            template=spec.template.name if spec.template is not None else None,
                            parameters=reference_params,
                            reference_rows=reference_rows,
                            reference_identity=(str(spec.model_version_id), spec.id_list.checksum)
                            if spec.model_version_id is not None
                            else None,
                        )
                    )
                return {
                    "attempt": claim.attempt,
                    "path_taken": "influence_precheck",
                    "metrics": metrics,
                    "artifacts": [],
                }
            if spec.evaluation_kind == "candidate":
                if (
                    spec.base_model is None
                    or spec.candidate_model is None
                    or spec.candidate_exclusion is None
                    or spec.id_list is None
                    or spec.profile is None
                    or spec.template is None
                    or spec.parameters is None
                ):
                    raise LetheError("unsupported", "candidate evaluation inputs are missing", retryable=False)
                dataset = spec.dataset.model_dump(mode="json")
                exclusion = spec.candidate_exclusion.model_dump(mode="json")
                retained = ctx.reader.read(dataset, exclusion)
                forgotten = ctx.reader.read_forgotten(dataset, spec.id_list.model_dump(mode="json"))
                holdout = ctx.reader.read_split(dataset, "test", exclusion)
                base = ctx.read_input(spec.base_model.key, spec.base_model.checksum, MAX_MODEL_BYTES, "models")
                candidate = ctx.read_input(
                    spec.candidate_model.key, spec.candidate_model.checksum, MAX_MODEL_BYTES, "models"
                )
                probe = None
                if spec.backdoor_probe is not None:
                    if len(spec.backdoor_probe.feature_indices) != len(spec.backdoor_probe.values):
                        raise LetheError("invalid_result", "probe shape is invalid", retryable=False)
                    probe = (
                        spec.backdoor_probe.feature_indices,
                        spec.backdoor_probe.values,
                        spec.backdoor_probe.target_class,
                    )
                p = spec.parameters
                metrics = candidate_evaluation(
                    base,
                    candidate,
                    retained,
                    forgotten,
                    holdout,
                    template=spec.template.name,
                    parameters=TemplateParams(
                        epochs=p.epochs,
                        batch_size=p.batch_size,
                        learning_rate=p.learning_rate,
                        l2=p.l2,
                        seed=p.seed,
                        hidden_units=p.hidden_units or 32,
                    ),
                    seed=spec.seed,
                    bootstrap_b=spec.profile.bootstrap_b,
                    confidence=spec.profile.confidence,
                    probe=probe,
                    reference_seeds=spec.profile.reference_seeds,
                    reference_identity=(str(spec.reference_base_model_version_id), spec.id_list.checksum)
                    if spec.reference_base_model_version_id is not None
                    else None,
                )
                return {
                    "attempt": claim.attempt,
                    "path_taken": "candidate",
                    "metrics": metrics,
                    "artifacts": [],
                }
            raise LetheError("unsupported", "evaluation kind is not installed", retryable=False)
        raw = ctx.read_input(spec.dataset.key, spec.dataset.checksum, MAX_DATASET_BYTES, "datasets")
        excluded: frozenset[str] = frozenset()
        if spec.dataset.exclusion is not None:
            exclusion = ctx.read_input(
                spec.dataset.exclusion.key,
                spec.dataset.exclusion.checksum,
                MAX_IDLIST_BYTES,
                "models",
            )
            excluded = frozenset(parse_id_list(exclusion))
        return {
            "attempt": claim.attempt,
            "path_taken": "dataset_validation",
            "metrics": validate_parquet(raw, excluded),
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
