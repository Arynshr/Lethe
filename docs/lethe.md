# Lethe — Distributed Model Repair & Unlearning Orchestration Platform

> A lightweight **control plane** that treats forgetting, rollback, and drift-triggered repair as one abstraction: *move a model to a target influence-state*. All heavy compute (training, unlearning, evaluation) runs on remote workers — the control plane never loads a model or dataset rows.

Named after the river of forgetting (Greek myth).

**Revision v3.** Aligned with `security.md` (mandatory) and `instructions.md`. Precedence: human instruction > `security.md` > `instructions.md` > `lethe_implementation.md` > this file. Main changes vs v2:
- Dispatch is a **Postgres claim with lease/attempt fencing**; Redis removed (§3.1).
- Results flow over **worker-token REST**, not HMAC webhooks; no inbound call to workers, no worker DB access (§3.1–3.2).
- Control plane **never launches workers** (no `os/exec`, no docker socket, no outbound SSH). Backends are labels on worker records (§5).
- Added forget semantics (tombstones, exclusion lists, `forget_seq`, `base_moved`, candidates) (§4), the exactness rule (§7.5), security posture (§11), API surface under `/v1` (§16).
- Plugin contract fixed: strategy code runs only on workers (`plan` / `execute` / `describe`); the control plane builds job specs from DB rows (§7).
- **v3.1:** local-machine profile and resolved open decisions (§17; `lethe_implementation.md` §11).
- **Fiber v2 confirmed** as the HTTP framework (§12, ADR-0001).
- Wording follows SEC-DATA-08: this system removes *influence* from model versions; it does not purge source data.

---

## 1. Core Architectural Decision

**Control (orchestration, state, scheduling, auth, UI) and Execution (training, unlearning, evaluation) are strictly separated.** The control plane dispatches jobs and judges results; it never executes model-level compute.

- **Control plane → Go.** API, scheduler, policy, registry, auth/RBAC, audit. Single static binary.
- **Compute plane → Python.** Training, unlearning, evaluation workers (PyTorch, scikit-learn, River).
- **Frontend → TypeScript + React, Vite SPA** embedded in the Go binary.
- **Interop rule:** Go and Python never share a process or code. They interact only through the REST contract in `contracts/` and the shared object store.

**Deployment posture — CPU-first, GPU-ready.** Everything runs on one CPU machine for dev/demo, then moves to real GPU hardware by config only.
- Local dev: Postgres, local CPU worker image, small models (<10M params), filesystem artifact backend (dev/test only).
- Hosted: GPU worker image on remote hosts, managed Postgres, S3-compatible store.
- **Hard rule:** no code path assumes a GPU. Workers detect CUDA and fall back to CPU with a warning; strategies that require GPU declare `min_hardware: gpu` and are **rejected at the API** (`422`) when no GPU worker is registered — never queued, never silently run on CPU (§9.6).
- **Dev equals prod** structurally (SEC §0.5): same DB engine, same auth, same worker protocol. Dev-only switches are limited to those in SEC-FS-05.

---

## 2. What This Project Is

Infrastructure, not an unlearning-algorithm repo:
- **Repair requests** (forget / rollback / drift), dataset lineage, strategy selection and remote execution are first-class DB entities.
- Three triggers → one pipeline: forget a sample set, roll back to a prior version, auto-repair on drift.
- Strategies are plugins; SISA ships fully working as plugin #1 of N.
- Why a platform: multi-run history, async remote execution, auditability, retries/resume, and a queryable record of what changed, when, why, by whom, with what evidence and which guarantee.

---

## 3. High-Level Architecture

```
 Web UI (Vite SPA, embedded) ──REST /v1──  Fiber API (control plane, Go)
   Auth (JWT, DB role)   Policy (pure)   Registries   Repair Orchestrator
   Scheduler (claim, lease reaper, max-runtime, admission)
   Strategy Registry   Lineage / Tombstones   Audit (same-tx)   Health
        │                                           │
   PostgreSQL (jobs table is the queue)      Object store (API: write-only
        ▲                                     datasets/ drift/ repairs/)
        │ worker-token REST over TLS (outbound-only from workers)
        │
   Workers (Python) — local CPU or remote GPU, started out-of-band
     claim → heartbeat → plan → execute → complete | fail
     DataReader (exclusion always applied) · Plugins (scoped ctx) · Platform evaluation
```

### 3.1 Communication model

| Purpose | Mechanism | Direction | Why |
|---|---|---|---|
| Dispatch | `POST /v1/worker/claim` (capped long-poll); server selects with `FOR UPDATE SKIP LOCKED`, grants lease + `attempt` | Worker → control plane | Workers sit behind NAT/firewalls; only outbound connections work uniformly. Postgres is already the source of truth, so the queue adds no second system to lose |
| Progress | `POST …/heartbeat` every 30 s (monotonic elapsed delta) | Worker → control plane | Staleness uses control-plane receipt time only |
| Plan | `POST …/plan` — worker proposes path + artifact kinds; server runs policy, returns server-generated artifact slots or denies (`plan_denied`, audited) | Worker → control plane | Keeps guarantee/path policy and key generation server-side (SEC-ART-04, SEC-DATA-09) |
| Result | `POST …/complete` / `…/fail` with `attempt` fencing | Worker → control plane | One SQL predicate: job, `running`, lease owner, attempt (SEC-WRK-04) |
| Strategy registration | `POST /v1/worker/strategies` (worker reports manifests; stored disabled; mismatch rejected + audited) | Worker → control plane | Workers have no DB role |
| Cancel | Status becomes `cancelled`; the worker's next call gets `409 stale_attempt` and abandons the job | — | No inbound channel needed |

Plain REST/JSON (curl-able, replayable), not gRPC. Long-poll is implemented as bounded repeated short transactions — no `LISTEN/NOTIFY`, no session advisory locks (pooler-safe, SEC-DB-08).

### 3.2 Trust boundary

Worker routes are an **inbound write path from an untrusted network** (rented GPU box, lab machine, spot instance). They are authenticated by revocable hashed worker tokens (`lw_` prefix), TLS-verified, strictly schema-validated, size-capped and fenced by `attempt`. User JWTs are rejected on worker routes and worker tokens on user routes. A compromised worker can submit a bad model; the approval gate, platform-owned evaluation and version provenance mitigate (not prevent) this — an accepted residual risk (SEC §1.3).

---

## 4. Unified Repair Workflow (flagship flow)

```
Trigger
 ├─ Forget   (operator: sample IDs → influence removal)
 ├─ Rollback (operator: re-point to a prior ModelVersion)
 └─ Drift    (automatic: drift_check job → system-user request)
        ▼
 Policy & Target Resolver (head dataset version, base model version, rollback safety)
        ▼
 Strategy Selection (registered + enabled; guarantee requirement checked)
        ▼
 Job-spec build from DB rows → validate vs manifest JSON Schema
        ▼
 Admission control (429) → hardware-aware routing (422)
        ▼
 Worker claims → plan (policy check) → execute (DataReader, checkpoints)
        ▼
 Platform evaluation job (forget acc, retain acc, MIA, drift score)
        ▼
 pending_approval → human admin ≠ requester approves (one transaction)
        ▼
 Candidate dataset/model versions promoted to head/current; audit `forget_applied`
```

**Forget.** IDs arrive in the request body (≤ `MAX_FORGET_IDS`), are streamed into an `id_list` artifact under `repairs/`, and exist nowhere else — never in DB columns, logs, audit or errors. Matching IDs against the dataset happens **on the worker** (the control plane never reads rows). Outcomes: all unknown → `infeasible (no_matching_samples)`; partial → proceed, record only counts; already tombstoned → `already_forgotten`, idempotent. A candidate dataset version is created with a cumulative exclusion list (child ⊇ parent, verified by the worker and reported as a typed flag; control plane rejects if absent), `forget_seq` incremented. Reintroducing a tombstoned ID in any upload → reject.

**Rollback.** Allowed only if the target version's `applied_forget_seq == head forget_seq`, checked at creation **and** approval; missing value → deny. No training job; policy check → approval → promote.

**Drift.** A `drift_check` job evaluates an uploaded batch on a worker; a triggered event creates a repair request with `requested_by` = `system` user. The `system` user can never approve; a different human admin does.

**Approval** (one transaction, row locks on repair, model, dataset head): status check, role and requester ≠ approver, `current_version_id == base_model_version_id` (else `409 base_moved`), rollback safety, guarantee ≥ required, candidate integrity. Concurrent approve/reject → conditional UPDATE; loser gets `409`. Candidates never become current without approval; rejection discards them.

**Training.** Dataset upload (streamed, hashed) → append-only dataset version (optimistic concurrency) → `train` job on a **head** version → model version `ready` (becomes `current` only via admin promotion, §17).

**Experiment.** Select dataset version + model + backend → admission → claim → result → compare runs. Same pipeline, no repair semantics.

---

## 5. Compute Backends (deliberately narrow)

| Backend label | Use | Hardware |
|---|---|---|
| `local` | Demos, plugin dev, unit-test scale; worker started by compose | CPU |
| `remote` | Real GPU compute; same worker image on a remote host (systemd/container), outbound-only | GPU (CPU fallback only with explicit warning, and never for `min_hardware: gpu`) |

- The **backend label comes only from the server-side worker record**; reported capabilities (`cuda_available`, `gpu_count`, `total_vram_mb`) are routing hints, never access grants (SEC-WRK-03).
- Workers are started out-of-band. The control plane has no `os/exec`, docker socket or outbound SSH. Cloud/K8s adapters that launch workers are Phase 4 and require a documented security exception.
- Orchestrator code depends only on the small backend interface in `compute-adapters/` (submit, cancel, capabilities); adding a launcher later changes no orchestrator code.
- Routing is capability-aware: a `gpu` job is never routed to, nor claimable by, a worker without CUDA.

---

## 6. Identity, RBAC & Approval

Roles: `viewer` (read) < `operator` (+ create experiments, train, forget/rollback) < `admin` (+ approve/reject, users, workers, strategies).

- JWT HS256 pinned, 8 h max, DB role authoritative (claim informational). argon2id, uniform login, throttling. No signup/reset/SSO/cookies/refresh.
- One central route→role table; boot fails on any unannotated route; privileged use-cases re-check role.
- Actor identity only from the principal. **SoD:** `approved_by ≠ requested_by` in handler and DB `CHECK`. Approver must be a human admin. Last admin can't be removed; first admin only via `bootstrap-admin`.
- Secrets: closed inventory (JWT key, DB URL, object-store credentials, worker tokens, bootstrap password), env/secret manager only, redacting types, never in DB/logs. Rotation documented in `deploy/README.md`.
- Single-organization model; no per-project ACLs or multi-tenancy until a second tenant exists.

---

## 7. Extendable Unlearning Strategy Architecture

Strategies are Python packages that run **only on workers**. The control plane never imports or calls plugin code.

### 7.1 Contract
- `plan(job_spec, ctx) -> plan` — proposes path and expected artifacts; the server's `plan` endpoint applies policy before any work.
- `execute(job_spec, ctx) -> {artifacts, metrics, path_taken}` — `ctx` is the only handle (job-scoped store, checkpoint writer, `DataReader`, heartbeat, clock, seeded RNG, logger). No credentials, raw store client, environment, network or subprocess.
- `describe() -> {name, exact_unlearning, supported_metrics, min_hardware}`.
- Job specs are built by the control plane from DB rows and validated against the manifest's JSON Schema (by `job_spec_schema_version`) before any worker can claim them. Validation errors go to the requester, never to a worker.

### 7.2 Manifest (`manifest.yaml`, data only, never executed)
`name`, `version`, `api_version`, `min_hardware`, `exact_unlearning`, `job_spec_schema`, `supported_metrics`, `max_state_bytes`, `max_runtime_ms`.

### 7.3 Discovery and registration
- Installed at **image build time** from hash-pinned packages; discovered via entry-point group `lethe.strategies` plus a package-name allowlist; duplicate names → worker refuses to start. Adding a strategy = new package + image rebuild; no orchestrator/scheduler/API change.
- Workers report manifests via `/v1/worker/strategies`. New `(name, version)` registers **disabled**; an admin enables it. Manifests are immutable per `(name, version)`: first registration wins; a different manifest is rejected and audited.
- Shipped: `sisa` (working, CPU-capable — verify by real timing test), stubs `gradient_reversal`, `fine_tune`, `full_retrain` (`min_hardware: gpu`), all disabled.

### 7.4 Stored guarantee
Every repair result stores `guarantee ∈ {exact, approximate}` and `path_taken`. The **server** derives `guarantee` from the stored manifest and the approved `path_taken` (§7.5); workers and clients cannot supply or upgrade it. UI/API show the stored value verbatim.

### 7.5 Exactness rule
`guarantee = exact` only if all hold: (1) the manifest declares `exact_unlearning: true`; (2) `path_taken` is the strategy's declared exact path (for SISA: every shard containing a forgotten sample is retrained from its pre-influence state on exclusion-filtered data, with all reads via `DataReader`; unaffected shards are bit-identical by checksum); (3) the `plan` was allowed by policy for that path. Any fallback (cost cutoff, fine-tune shortcut, partial retrain) is `approximate`. A request with `required_guarantee = exact` is never satisfied by an approximate path — it fails `infeasible` or is denied at `plan`. *(Design decision — confirm with the human before Phase 2.)*

---

## 8. Data Model (overview — exact SQL in `lethe_implementation.md` §2)

`users` · `projects` · `datasets` · `dataset_versions` · `models` · `model_versions` · `experiments` · `workers` · `worker_tokens` · `unlearning_strategies` · `jobs` · `repair_requests` · `drift_events` · `artifacts` · `metrics` · `audit_logs` · `idempotency_keys`.

Invariants:
- One `repair_requests` table with a `type` column.
- Version chains (`parent_version_id`) are append-only; writers supply the expected HEAD; mismatch → `409`. A partial unique index enforces one live child per parent.
- `dataset_versions` carry `forget_seq` and an exclusion-list artifact reference; `model_versions` carry `applied_forget_seq`, `guarantee`, `path_taken`; `models.current_version_id` changes only via approval/promotion.
- `jobs.dedup_key` unique; job lease fields (`lease_owner`, `attempt`); status changes only via the single transition function.
- `audit_logs` is append-only (`REVOKE UPDATE, DELETE, TRUNCATE` from the app role), written in the same transaction as the change.
- No column stores sample IDs; `reason` is DB-only and operator/admin-visible.
- Roles `lethe_migrator` (DDL) and `lethe_app` (DML only); workers have no DB role. JSONB is schema-validated and size-bounded. Postgres in every environment; no SQLite.

---

## 9. Failure Modes, Fallbacks & Fail-Safes

### 9.1 Queue durability
The `jobs` table **is** the queue, so there is no second store to lose. Crash safety = one transaction per state change. After restart, the scheduler's first sweep re-evaluates leases.

### 9.2 Worker result trust & ordering
- Unauthenticated, revoked or wrong-type tokens → `401` (revoked-token use audited, aggregated per source/window).
- Job-scoped calls must match job id + `status='running'` + `lease_owner` + `attempt` in one predicate; otherwise uniform `409 stale_attempt`, true reason audited internally.
- Allowed transitions only (§9.3 table); terminal states never change; replays and out-of-order results are discarded and logged.
- Worker JSON is untrusted: strict schema, unknown fields rejected, size/count caps, finite numbers, result IDs equal the job's, artifact kinds allowed per job type; never partially applied.

### 9.3 Job state machine
`queued→running` (claim) · `running→{succeeded|failed|cancelled|stale}` · `queued→cancelled` · `stale→queued` (retry, resume from checkpoint) · `stale→failed` (retries exhausted). There is no separate `dispatched` state: under pull, the claim is the dispatch.

### 9.4 Crash, reclaim and double execution
A worker that dies leaves a `running` job with no heartbeats; after 90 s (control-plane receipt time) it becomes `stale` and is re-queued with `retry_count + 1` and its last verified checkpoint. Duplicate side effects are prevented by `attempt` fencing, write-once object keys and `UNIQUE(uri)` — a zombie's late `complete` gets `409`. `dedup_key` guards duplicate *submission* (same repair twice → one job). Checkpoints are written tmp → checksum → atomic rename; the checksum is verified on every read (mismatch → non-retryable `artifact_corrupt`, audited). Formats: safetensors/JSON/Parquet only.

### 9.5 Backpressure / admission
`queued + running` per backend vs a configured limit; over limit → `429` with a clear message, never unbounded queueing. Local dev default = 1. Upload and long-poll concurrency and per-token/per-user rate limits are bounded.

### 9.6 Hardware mismatch
Strategy manifests declare `min_hardware`; workers report capability hints. A GPU-required job with no eligible GPU worker is rejected at the API with `422` naming the missing capability; the claim predicate also refuses a CPU worker.

### 9.7 Version races
Optimistic concurrency on dataset/model HEAD → `409` for the loser; no silent forks. Concurrent approvals: conditional UPDATE, one winner.

### 9.8 Heartbeat, clocks and runaway jobs
Workers send monotonic elapsed deltas; staleness is computed from control-plane receipt time. A per-job-type **max runtime** fails a job even with fresh heartbeats (audited, lease released).

### 9.9 Storage exhaustion
Dev filesystem backend only: retention GC via `expires_at`. In hosted mode the control plane never deletes artifacts; bucket lifecycle rules on `repairs/` and `checkpoints/` handle orphans (documented in `deploy/README.md`). Orphaned `id_list` artifacts remain sensitive.

### 9.10 Health and dependencies
`/healthz` (alive), `/readyz` (DB reachable). DB down → `503`, `/readyz` false, never authenticate from cache. Missing/weak config → refuse to boot. Policy error/nil/unknown enum → deny (`policy_indeterminate`). Audit write failure aborts the state change. Exclusion list unreadable → job fails. Rate-limiter state lost → in-process fallback, never disabled.

### 9.11 Upload failures
Streamed, hashed while streaming, server-generated key; partial objects deleted on error/disconnect/limit; no partial DB state.

### 9.12 Manifest poisoning / unknown versions
Changed manifest for an existing `(name, version)` → rejected and audited; unknown job type, payload version, `api_version` or field → non-retryable `unsupported`.

---

## 10. Evaluation Framework

Never "just compare accuracy." Platform-owned evaluation (runs on workers, not in plugins) produces:
- Forget-set accuracy (should drop), retain-set accuracy (should stay stable).
- Membership-inference resistance — a **weak signal, not proof**; labelled as such.
- Post-repair drift score (drift repairs).
- The stored `guarantee` and `path_taken`; approximate results carry a visible badge on the approval screen.

Metric values are finite and range-checked. Pass/fail thresholds for approval are configuration, shown to the approver, and never auto-approve. (Threshold defaults: *open decision, §17*.)

---

## 11. Security Posture

- **Authoritative rules:** `security.md`. This file only records architectural consequences.
- **Data classes:** sample IDs live only in `id_list` artifacts and the in-flight request; dataset rows only in the object store; `reason` DB-only; emails only on the admin screen; storage URIs and job payloads never in user-facing responses.
- **Wording (SEC-DATA-08):** the system never claims data is "erased", "deleted" or "compliant". Standard phrasing: *"influence removed from version X with guarantee G; source data not purged."* Audit action: `forget_applied`.
- **Accepted residual risks:** bad model from a compromised worker (mitigated by approval + evaluation); plugins are trusted code; forgetting is logical (source data and backups are not purged — a documented gap); single HS256 key, no MFA, `sessionStorage` token; MIA is weak evidence.
- **Audit:** required events per SEC-LOG-06; security events aggregated per source/window; append-only; viewer-readable, safe by construction.

---

## 12. Tech Stack

| Layer | Choice |
|---|---|
| Control-plane API | Go (latest stable, exact-pinned), **Fiber v2** (ADR-0001: chosen for simplicity; Fiber/fasthttp equivalents of the `net/http` rules are specified in `lethe_implementation.md` §6.1) |
| Frontend | TypeScript + React, Vite static SPA embedded via `embed.FS` (no SSR) |
| Auth | JWT HS256 + DB-authoritative RBAC; argon2id |
| DB | PostgreSQL in all environments; `sqlc`, `golang-migrate` |
| Dispatch | Postgres claim (`SKIP LOCKED`) + lease/attempt fencing |
| Artifacts | safetensors / JSON / Parquet; dev filesystem backend (never in prod), prod S3-compatible, private + encrypted, no presigned URLs |
| Local runtime | Docker Compose (services bound to `127.0.0.1`), CPU-only worker image |
| Worker ML | PyTorch (CPU wheels default), scikit-learn, River — worker images only |
| Metrics/monitoring | Deferred to Phase 3 and stop-and-ask (Prometheus/Grafana/MLflow are new services); `/metrics`, if added, on a loopback-only listener |

**Rule of thumb:** if a dependency needs `torch`, it belongs on a worker image, never in the Go binary. No telemetry, analytics, crash SDKs or phone-home; control-plane outbound = Postgres and the object store only.

---

## 13. Repository Structure

Authoritative layout and dependency direction: `instructions.md` §5. Summary:

```
lethe/
├── instructions.md, security.md, Makefile
├── contracts/                 # wire JSON Schemas, manifest schema, enums, error codes
├── control-plane/             # Go: cmd/server, internal/{api,auth,policy,scheduler,registry,queue,workerapi,health,store,audit,config}, migrations/
├── compute-adapters/          # Go: backend interface + pull implementation
├── worker-runtime/lethe_worker/   # Python: client runner checkpoint capabilities datareader ctx evaluation errors config
├── plugins/unlearning_strategies/<name>/   # strategy package + manifest.yaml + job-spec schema + tests
├── frontend/src/
├── deploy/  configs/  docs/{adr,security-exceptions}/  scripts/  tests/{fixtures,e2e}/
```

---

## 14. Phased Roadmap

| Phase | Scope | Exit demo (unmocked, in CI) |
|---|---|---|
| 0 | Skeleton, CPU only: Fiber API, Postgres schema + roles/grants, auth/RBAC, registries with optimistic concurrency, claim/heartbeat/complete, trivial sklearn worker, health/ready, security CI gates | curl: project → toy dataset → train → `queued→running→succeeded`; checksum verified via API; unauthenticated and wrong-token calls rejected |
| 1 | Remote worker + SISA: scheduler reliability (stale/retry/resume, max runtime, admission), job-spec validation, hardware-aware routing, strategy registration/enable | Same pipeline on a remote box; survives `kill -9` via resume; forged/revoked/zombie worker call rejected and audited |
| 2 | Unified repair: lineage/tombstones, `repair_requests`, resolver, `plan` policy, platform evaluation, approval gate | Forget → SISA → validated → evaluated → `pending_approval` → *different* admin approves; self-approval rejected; `base_moved` and rollback fail-closed demonstrated; full audit trail |
| 3 | Observability + strategies: loopback metrics (approval needed), gradient_reversal, fine_tune, full_retrain (GPU-refused on CPU pool), drift → auto repair | Drift event auto-creates repair; `full_retrain` refused on CPU pool |
| 4 | Deferred: K8s/cloud launch adapters (need security exception), multi-tenant RBAC, compliance reporting | — |

**Non-goal for all phases:** full-scale training/unlearning inside the control plane. Do not start a phase until the previous exit demo passes in CI.

---

## 15. What Makes This "Real"

- Every workflow runs against actual code — no mocked worker responses, no `subprocess` standing in for a scheduler.
- Live demo path (one CPU machine): create project → upload dataset → train (local CPU worker) → inject poison or drift → repair request → worker executes SISA → evaluation → approval → dashboard. The same path works against a GPU host by changing worker config only.
- Biggest risk guarded against: architecture astronautics. Every phase ships a runnable demo before the next abstraction.

---

## 16. API Surface (all under `/v1`; unauthenticated: `auth/login`, `/healthz`, `/readyz`, static UI)

| Group | Routes |
|---|---|
| Auth | `POST /auth/login` |
| Admin | `/users`, `/workers` (create → token shown once, `revoke`, `rotate`), `/strategies` (`enable`, `disable`) |
| Registry | `/projects`, `/datasets` (+ streamed version upload), `/models` (+ versions; `POST /model-versions/{id}/promote`, admin), `/experiments` |
| Repair | `/repair-requests` (create; `approve`, `reject`, `cancel`), `/drift-events` (+ batch upload) |
| Ops | `/jobs` (read; `cancel`), `/jobs/{id}/metrics`, `/audit-logs` (viewer) |
| Worker (worker-token chain) | `POST /worker/claim`, `/worker/jobs/{id}/{heartbeat,plan,complete,fail}`, `POST /worker/strategies` |

Conventions: plural kebab-case nouns, `snake_case` JSON, cursor pagination (`limit ≤ 200`), `202` for async job creation, `Idempotency-Key` on creates, one error envelope (`code`, `message`, `request_id`), `405` for unexpected methods, unknown `/v1/*` → JSON `404`. Response DTOs are allowlists (no storage URIs, job payloads, hashes, lease data). Routes/roles listed here are spec-defined; additions are stop-and-ask.

---

## 17. Decisions Resolved (v3.1) — override any of these before the affected phase

1. **Promotion of trained versions:** a `ready` model version becomes `current` only via admin-only `POST /v1/model-versions/{id}/promote` (spec-defined, audited, promoter ≠ the experiment's creator). Repair candidates are promoted only through the approval gate.
2. **Plugin `plan` contract and exactness rule (§7.5):** accepted as written; SISA's exact path as defined in §7.5.
3. **Evaluation thresholds:** configuration in `configs/*.yaml`, shown to the approver as advisory flags, never auto-approving. Tentative defaults: retain-set accuracy drop ≤ 2 pts vs base; |forget-set accuracy − holdout accuracy| ≤ 5 pts (forgotten samples should look unseen); MIA advantage over chance ≤ 5 pts. Tune on toy data in Phase 2; changes are config-only PRs.
4. **TLS:** local = plain HTTP on `127.0.0.1` with `--insecure-local` (loopback only, loud log). Hosted = trusted reverse proxy terminates TLS (`TRUSTED_PROXIES`); Fiber native TLS is not used.
5. **Fiber:** v2 locked through Phase 2 (mature, widely known by agents, hardening profile already mapped). A v3 migration needs an ADR after the official stable release is verified (v3 needs a newer Go and changes the context type); re-prove all §6.1 tests on migration.
6. **Prometheus/Grafana/MLflow/Slack:** still deferred, stop-and-ask.
7. **Local-machine profile:** see `lethe_implementation.md` §11.

No decision blocks Phase 0.

---

## 18. Keywords

Machine Unlearning · Model Rollback · Drift-Triggered Repair · Distributed Job Orchestration · Plugin Architecture · SISA · Minimal RBAC · Segregation of Duties · Lease/Attempt Fencing · Pull-Based Workers · Postgres Queue · Fiber · CPU-First Development
