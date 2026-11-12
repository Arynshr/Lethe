# Lethe — Implementation Plan (Production-Grade)

> Companion to `lethe.md` (architecture v3). Execution-focused: locked decisions, schema, contracts, Fiber profile, and phase-by-phase tasks with exit criteria. Governed by `security.md` (mandatory) and `instructions.md` (conventions). Precedence: human > `security.md` > `instructions.md` > this file > `lethe.md`.
>
> **v3 changes:** Postgres claim + fencing replaces Redis; worker-token REST replaces HMAC webhooks; Postgres in all environments; control plane never launches workers; schema corrected and extended (security columns, creation order, strategies moved to Phase 1); `dispatched` state removed; Fiber hardening profile added (§6.1); artifact formats safetensors only; phase exit criteria include security tests.

---

## 0. Locked Decisions (do not revisit mid-build)

| Decision | Choice | Rationale |
|---|---|---|
| Control-plane language | Go, latest stable, exact-pinned | thin binary, native concurrency |
| HTTP framework | **Fiber v2** (ADR-0001; v3 move needs an ADR) | simplicity; `net/http`-specific security rules are mapped in §6.1 |
| Compute language | Python 3.11+ (newest minor the pinned torch supports) | ML ecosystem |
| Dispatch | Postgres claim (`FOR UPDATE SKIP LOCKED`) + lease/attempt fencing; capped long-poll by repeated short transactions | outbound-only workers; DB is source of truth; no extra service |
| Worker protocol | Worker-token REST over TLS: `claim`, `heartbeat`, `plan`, `complete`, `fail`, strategy registration | no inbound port to workers; fencing closes zombie/replay |
| Worker auth | `lw_` + 32 CSPRNG bytes, SHA-256 at rest, constant-time compare, shown once | revocable, narrow |
| DB | PostgreSQL in all environments; `sqlc`; `golang-migrate` (plain SQL, reversible) | dev = prod; roles/grants/`SKIP LOCKED` need it |
| Queue/Redis | None | removed; reintroduction needs ADR + human approval |
| User auth | JWT HS256 pinned, 8 h max, DB role authoritative; argon2id; no refresh/signup/reset/SSO/cookies | minimal RBAC |
| Approval | `admin` only, human, requester ≠ approver (handler + DB CHECK) | segregation of duties |
| Secrets | Closed inventory (JWT key, DB URL, object-store creds, worker tokens, bootstrap password); env/secret manager | never in DB rows or logs |
| Artifacts | safetensors / JSON / Parquet only; dev filesystem backend (never prod); prod S3-compatible; no presigned URLs | no code-execution via artifacts |
| Frontend | TypeScript + React, Vite static SPA, `embed.FS` | no SSR, strict CSP |
| Hardware posture | CPU-first; GPU-required jobs rejected at API (`422`) when no GPU worker | no silent wrong-hardware runs |
| Dev concurrency | 1 concurrent job per backend (admission control) | single CPU box |
| Local profile | §11 (filesystem artifacts, slim worker image, safetensors reference models, HTTP on loopback) | one-command start, ≤ 1 GB RAM |
| Workers | Started out-of-band (compose/systemd); control plane has no `os/exec`, docker socket or outbound SSH | blast radius |
| Experiment tracking / metrics stack | MLflow, Prometheus, Grafana deferred; each stop-and-ask | no new services/telemetry |

**If any of the above must change, stop and re-spec — don't drift silently.**

---

## 1. Repository Bootstrap

Authoritative layout, naming and dependency direction: `instructions.md` §5. Control plane packages: `api auth policy scheduler registry queue workerapi health store audit config` under `internal/`. Worker modules: `client runner checkpoint capabilities datareader ctx evaluation errors config`.

**Task 1.1:** Init Go module, Python package (`uv`, hashed lockfile), Vite app; compose with `postgres` (digest-pinned, bound to `127.0.0.1`, credentials via `${VAR:?required}`) and a local artifact volume. No Redis.
**Task 1.2:** CI from day one (required, merge-blocking): gitleaks, govulncheck, pip-audit, npm audit, golangci-lint (gosec), ruff (`S`), pyright strict, ESLint (security), image scan, lockfile/pin check, `-race` tests. Actions pinned to SHA, `permissions: contents: read`.
**Task 1.3:** `.env.example` with `REPLACE_ME` placeholders for the closed secret inventory only; `.env` gitignored and dockerignored. Boot refuses weak/placeholder secrets.
**Task 1.4:** Root `Makefile` (`fmt lint test build check demo`), `.editorconfig`, pre-commit (formatters + gitleaks), CODEOWNERS (`auth/`, `policy/`, `migrations/`, `store/` transition code, URI validation, `.github/`, `deploy/`, `contracts/`, `security.md`).
**Task 1.5:** ADR-0001 (Fiber), `AGENTS.md`/`CLAUDE.md` pointing to `instructions.md`.
**Task 1.6:** `deploy/README.md` skeleton: secret rotation, DB roles/grants, bucket lifecycle (`repairs/`, `checkpoints/`), credential scopes, egress gaps, backup gap.

---

## 2. Database Schema (Postgres; Phase marked; creation order fixed)

Migrations are applied by `lethe_migrator`; the app connects as `lethe_app` (DML only; workers have no DB role). Roles are created out-of-band; migrations only `GRANT`/`REVOKE`. Every JSONB is schema-validated in code and size-bounded in DB. No column stores sample IDs.

```sql
-- === 0001 (Phase 0) ===
CREATE TABLE users (
  id UUID PRIMARY KEY,
  email TEXT NOT NULL,                              -- stored normalized
  password_hash TEXT,                               -- NULL only for 'system' user (cannot authenticate)
  role TEXT NOT NULL CHECK (role IN ('viewer','operator','admin')),
  enabled BOOLEAN NOT NULL DEFAULT true,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_lower_uq ON users (lower(email));

CREATE TABLE projects (
  id UUID PRIMARY KEY, name TEXT NOT NULL,
  owner_id UUID NOT NULL REFERENCES users(id),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE datasets (
  id UUID PRIMARY KEY,
  project_id UUID NOT NULL REFERENCES projects(id),
  name TEXT NOT NULL,
  head_version_id UUID,                             -- FK added below (circular)
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE dataset_versions (
  id UUID PRIMARY KEY,
  dataset_id UUID NOT NULL REFERENCES datasets(id),
  version_no INT NOT NULL,
  parent_version_id UUID REFERENCES dataset_versions(id),
  status TEXT NOT NULL CHECK (status IN ('candidate','head','superseded','rejected')),
  uri TEXT NOT NULL UNIQUE,                         -- internal only, never in API responses
  checksum TEXT NOT NULL, size_bytes BIGINT NOT NULL,
  forget_seq INT NOT NULL DEFAULT 0,
  exclusion_uri TEXT UNIQUE, exclusion_checksum TEXT,   -- id_list artifact; IDs never inline
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (dataset_id, version_no)
);
CREATE UNIQUE INDEX dataset_versions_one_child_uq
  ON dataset_versions (parent_version_id) WHERE parent_version_id IS NOT NULL AND status <> 'rejected';
ALTER TABLE datasets ADD CONSTRAINT datasets_head_fk FOREIGN KEY (head_version_id) REFERENCES dataset_versions(id);

CREATE TABLE models (
  id UUID PRIMARY KEY,
  project_id UUID NOT NULL REFERENCES projects(id),
  name TEXT NOT NULL,
  current_version_id UUID,                          -- FK added below
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE model_versions (
  id UUID PRIMARY KEY,
  model_id UUID NOT NULL REFERENCES models(id),
  version_no INT NOT NULL,
  parent_model_version_id UUID REFERENCES model_versions(id),
  trained_on_dataset_version_id UUID REFERENCES dataset_versions(id),
  applied_forget_seq INT NOT NULL DEFAULT 0,
  status TEXT NOT NULL CHECK (status IN ('ready','candidate','pending_approval','current','superseded','rejected')),
  guarantee TEXT CHECK (guarantee IN ('exact','approximate')),   -- server-derived, never worker/client-supplied
  path_taken TEXT,
  uri TEXT UNIQUE, checksum TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (model_id, version_no)
);
CREATE UNIQUE INDEX model_versions_one_current_uq ON model_versions (model_id) WHERE status = 'current';
ALTER TABLE models ADD CONSTRAINT models_current_fk FOREIGN KEY (current_version_id) REFERENCES model_versions(id);

CREATE TABLE workers (
  id UUID PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  backend_type TEXT NOT NULL CHECK (backend_type IN ('local','remote')),   -- server-side label only
  cuda_available BOOLEAN NOT NULL DEFAULT false,    -- reported hints, never grants
  gpu_count INT NOT NULL DEFAULT 0, total_vram_mb INT,
  last_seen_at TIMESTAMPTZ, revoked_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE worker_tokens (
  id UUID PRIMARY KEY,
  worker_id UUID NOT NULL REFERENCES workers(id),
  token_hash BYTEA NOT NULL UNIQUE,                 -- SHA-256; read only by dedicated auth query
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), revoked_at TIMESTAMPTZ
);

CREATE TABLE jobs (
  id UUID PRIMARY KEY,
  dedup_key TEXT NOT NULL UNIQUE,                   -- duplicate-submission guard
  type TEXT NOT NULL CHECK (type IN ('train','unlearn','evaluate','drift_check')),
  status TEXT NOT NULL CHECK (status IN ('queued','running','stale','failed','succeeded','cancelled')),
  backend_type TEXT NOT NULL CHECK (backend_type IN ('local','remote')),
  required_hardware TEXT NOT NULL DEFAULT 'cpu' CHECK (required_hardware IN ('cpu','gpu')),
  lease_owner UUID REFERENCES workers(id),
  attempt INT NOT NULL DEFAULT 0,                   -- fencing token, +1 per claim
  started_at TIMESTAMPTZ,
  last_receipt_at TIMESTAMPTZ,                      -- control-plane receipt time; never worker clock
  max_runtime_ms INT NOT NULL,
  job_spec JSONB NOT NULL CHECK (pg_column_size(job_spec) <= 65536),
  job_spec_schema_version TEXT NOT NULL,
  retry_count INT NOT NULL DEFAULT 0, max_retries INT NOT NULL DEFAULT 3,
  checkpoint_uri TEXT, checkpoint_checksum TEXT,
  result JSONB CHECK (result IS NULL OR pg_column_size(result) <= 262144),
  error_code TEXT, error_message TEXT CHECK (length(error_message) <= 1024),   -- sanitized
  created_by UUID NOT NULL REFERENCES users(id),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX jobs_claim_idx ON jobs (backend_type, created_at) WHERE status = 'queued';

CREATE TABLE experiments (
  id UUID PRIMARY KEY,
  project_id UUID NOT NULL REFERENCES projects(id),
  model_id UUID NOT NULL REFERENCES models(id),
  dataset_version_id UUID NOT NULL REFERENCES dataset_versions(id),
  job_id UUID NOT NULL UNIQUE REFERENCES jobs(id),
  created_by UUID NOT NULL REFERENCES users(id),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE artifacts (
  id UUID PRIMARY KEY,
  job_id UUID NOT NULL REFERENCES jobs(id),
  kind TEXT NOT NULL,
  uri TEXT NOT NULL UNIQUE,                         -- write-once; unique registration (SEC-ART-12)
  checksum TEXT NOT NULL, size_bytes BIGINT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  expires_at TIMESTAMPTZ                            -- dev filesystem GC only; NULL in hosted mode
);
CREATE TABLE metrics (
  id UUID PRIMARY KEY,
  job_id UUID NOT NULL REFERENCES jobs(id),
  name TEXT NOT NULL,
  value DOUBLE PRECISION NOT NULL CHECK (value BETWEEN -1e30 AND 1e30),   -- finite only
  recorded_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE audit_logs (
  id UUID PRIMARY KEY,
  actor_id UUID REFERENCES users(id),               -- no cascade deletes
  action TEXT NOT NULL,                             -- 'forget_applied', never wording implying erasure
  resource_type TEXT NOT NULL, resource_id UUID,
  metadata JSONB CHECK (metadata IS NULL OR pg_column_size(metadata) <= 4096),   -- per-action key allowlist
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE idempotency_keys (
  user_id UUID NOT NULL REFERENCES users(id),
  key TEXT NOT NULL CHECK (key ~ '^[A-Za-z0-9_-]{1,128}$'),
  body_hash BYTEA NOT NULL, resource_type TEXT NOT NULL, resource_id UUID NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, key)
);
-- grants (0001): lethe_app gets DML on required tables only (column-level on sensitive ones);
--   REVOKE UPDATE, DELETE, TRUNCATE ON audit_logs FROM lethe_app; no DDL, no SELECT * paths on hashes.

-- === 0002 (Phase 1) ===
CREATE TABLE unlearning_strategies (
  id UUID PRIMARY KEY,
  name TEXT NOT NULL, version TEXT NOT NULL, api_version TEXT NOT NULL,
  manifest JSONB NOT NULL CHECK (pg_column_size(manifest) <= 32768),   -- immutable per (name, version)
  enabled BOOLEAN NOT NULL DEFAULT false,           -- admin enables; new versions register disabled
  registered_by UUID NOT NULL REFERENCES workers(id),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (name, version)
);
ALTER TABLE jobs ADD COLUMN strategy_id UUID REFERENCES unlearning_strategies(id);
-- grants: lethe_app UPDATE (enabled) only on unlearning_strategies.

-- === 0003 (Phase 2) ===
CREATE TABLE drift_events (
  id UUID PRIMARY KEY,
  model_id UUID NOT NULL REFERENCES models(id),
  detector TEXT NOT NULL,
  score DOUBLE PRECISION NOT NULL, threshold DOUBLE PRECISION NOT NULL, triggered BOOLEAN NOT NULL,
  detected_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE repair_requests (
  id UUID PRIMARY KEY,
  type TEXT NOT NULL CHECK (type IN ('forget','rollback','drift')),
  project_id UUID NOT NULL REFERENCES projects(id),
  target_model_id UUID NOT NULL REFERENCES models(id),
  base_model_version_id UUID NOT NULL REFERENCES model_versions(id),    -- approval re-checks vs current
  base_dataset_version_id UUID REFERENCES dataset_versions(id),
  id_list_artifact_id UUID REFERENCES artifacts(id),                    -- forget IDs live here only
  rollback_to_version_id UUID REFERENCES model_versions(id),
  drift_event_id UUID REFERENCES drift_events(id),
  strategy_id UUID REFERENCES unlearning_strategies(id),
  required_guarantee TEXT NOT NULL DEFAULT 'any' CHECK (required_guarantee IN ('exact','any')),
  reason TEXT CHECK (length(reason) <= 1024),                           -- operator/admin-visible only
  status TEXT NOT NULL CHECK (status IN ('pending','strategy_selected','running','evaluating',
        'pending_approval','completed','rejected','cancelled','infeasible','failed')),
  infeasible_code TEXT,
  unknown_count INT, already_forgotten_count INT, forgotten_count INT,  -- counts only
  guarantee TEXT CHECK (guarantee IN ('exact','approximate')), path_taken TEXT,
  candidate_dataset_version_id UUID REFERENCES dataset_versions(id),
  candidate_model_version_id UUID REFERENCES model_versions(id),
  requested_by UUID NOT NULL REFERENCES users(id),
  approved_by UUID REFERENCES users(id), approved_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT no_self_approval CHECK (approved_by IS NULL OR approved_by <> requested_by),
  CONSTRAINT type_fields CHECK (
    (type = 'forget'   AND id_list_artifact_id IS NOT NULL) OR
    (type = 'rollback' AND rollback_to_version_id IS NOT NULL) OR
    (type = 'drift'    AND drift_event_id IS NOT NULL))
);
ALTER TABLE jobs ADD COLUMN repair_request_id UUID REFERENCES repair_requests(id);
```

**Task 2.1:** Migration 0001 + roles/grants (audit `REVOKE`), proven by a test running as `lethe_app` (UPDATE/DELETE/TRUNCATE on `audit_logs` and any DDL fail). **Task 2.2:** 0002 (Phase 1). **Task 2.3:** 0003 written now, applied in Phase 2. **Task 2.4:** `sqlc` typed queries; no `SELECT *` on sensitive tables; hashes only via dedicated auth queries. **Task 2.5:** Optimistic-concurrency helper in `registry/`: every version-chain write takes `expected_parent_id`, re-checks HEAD in-transaction, returns `409` on mismatch. **Task 2.6:** Set statement/lock/idle-in-transaction timeouts and a bounded pool; no network call inside a transaction; deadlock retry bounded.

---

## 3. Backend Interface (`compute-adapters/`) — lock before Phase 0 ends

The control plane never launches workers (no `os/exec`, docker socket, outbound SSH). A "backend" is a label on worker records; all backends use the same pull protocol. The interface is consumer-side, in `scheduler`:

| Method | Purpose |
|---|---|
| `Submit(ctx, JobRequest) error` | Insert a validated job row (`queued`) with `dedup_key`; DB-only |
| `Cancel(ctx, jobID) error` | Transition via the transition function; worker learns via `409` on its next call |
| `Capabilities(ctx, backendType) ([]WorkerCapabilities, error)` | Reported hints of non-revoked, recently seen workers, for `422` routing |

`JobRequest` carries: `type`, `strategy_id` (nullable), `required_hardware`, `backend_type`, `max_runtime_ms`, validated `job_spec`, `job_spec_schema_version`, `dedup_key`, `created_by`. No callback URL, no artifact fetch, no URIs returned to users. One `pull` implementation ships; future launchers (K8s/cloud) are Phase 4 and require a security exception.

**Task 3.1:** Interface + `pull` implementation + mock for orchestrator tests. **Task 3.2:** Remote GPU worker = same image started by systemd/container with a token (documented in `deploy/`, SEC-RUN-06); no control-plane SSH.

---

## 4. Wire Contracts (Go ↔ Python) — REST/JSON, single source in `contracts/`

All worker routes: `Authorization: Bearer lw_…` over TLS (verify on, redirects off), worker-token middleware chain only. Strict schemas, unknown fields rejected, finite numbers only. Go validates with a **maintained** JSON Schema library (verify maintenance per SEC-SUP-02; do not default to the older `gojsonschema`); Python validates with Pydantic v2 (`extra="forbid"`, strict). Shared fixtures in `tests/fixtures/` are validated identically on both sides.

| Route | Request (key fields) | Response |
|---|---|---|
| `POST /v1/worker/claim` | `worker_api_version`, `capabilities{cuda_available,gpu_count,total_vram_mb}`, `wait_ms` (capped) | `204`, or job: `job_id`, `attempt`, `type`, `strategy{name,version}`, `job_spec`, `job_spec_schema_version`, `required_hardware`, `max_runtime_ms`, `checkpoint{uri,checksum}` |
| `POST /v1/worker/jobs/{id}/heartbeat` | `attempt`, `elapsed_ms` (monotonic), `progress` (≤ 4 KiB) | `200` / `409 stale_attempt` |
| `POST /v1/worker/jobs/{id}/plan` | `attempt`, `path_taken` (enum), `artifacts[{kind}]`, `counts{unknown,already_forgotten,forgotten}` (counts only) | server-generated artifact slots (UUID keys, job prefix) or denial (`plan_denied`, audited) |
| `POST /v1/worker/jobs/{id}/complete` | `attempt`, `artifacts[{slot_id,checksum,size_bytes}]` (≤ 16), `metrics`, `checkpoint{…}`, `exclusion_superset_verified` (bool), `path_taken` | `200` / `409` |
| `POST /v1/worker/jobs/{id}/fail` | `attempt`, `code` (enum), `message` (≤ 1 KiB, sanitized) | `200` / `409` |
| `POST /v1/worker/strategies` | manifests `{name,version,api_version,…}` | registered disabled / conflict rejected + audited |

Rules:
- **Fencing:** every job-scoped call matches job id, `status='running'`, `lease_owner` = authenticated worker and `attempt` in **one SQL predicate**; mismatch → uniform `409 stale_attempt`, true reason audited internally.
- Result size ≤ 256 KiB; `guarantee` is **never** accepted from workers — the server derives it from the stored manifest and approved `path_taken` (`lethe.md` §7.5). Result identifiers must equal the job's own; artifact kinds are enforced per job type (e.g. `drift_check` cannot register `model`).
- Retryability is decided by the server from the `code` table (`artifact_corrupt`, `unsupported`, `invalid_result` non-retryable). Unknown job type/version/field → non-retryable `unsupported`.
- Worker payloads are built **only from DB rows**; the job-scoped URIs they contain are validated per SEC-ART-03 and never appear in user-facing DTOs.
- Heartbeat every 30 s; stale after 90 s from `last_receipt_at`; per-type max runtime enforced regardless of heartbeats.

**Task 4.1:** JSON Schemas for every route in `contracts/` + shared fixtures. **Task 4.2:** State-machine table as a Go map with a unit test enumerating every illegal transition. Allowed: `queued→running`, `queued→cancelled`, `running→{succeeded|failed|cancelled|stale}`, `stale→queued` (retry), `stale→failed`; terminal states never change. **Task 4.3:** Single transition function (conditional UPDATE); raw `UPDATE … SET status` forbidden (grep gate).

---

## 5. Plugin Contract (Python, strategies)

Strategy code runs only on workers; the control plane never imports plugin code.

- `plan(job_spec, ctx) -> plan` (proposed path/artifacts; server policy decides at `/plan`)
- `execute(job_spec, ctx) -> {artifacts, metrics, path_taken}`
- `describe() -> {name, exact_unlearning, supported_metrics, min_hardware}`

`ctx`: job-scoped artifact store, checkpoint writer (atomic: tmp → checksum → rename), `DataReader`, heartbeat, clock, seeded RNG, logger. No credentials, raw store client, environment, network or subprocess; writers reject keys outside the job's prefixes.

`manifest.yaml`: `name`, `version`, `api_version`, `min_hardware`, `exact_unlearning`, `job_spec_schema`, `supported_metrics`, `max_state_bytes`, `max_runtime_ms`. Data only; never executed.

**Task 5.1:** `sisa/` — shard-based, CPU-capable (verify with a real timing test on toy data). **Task 5.2:** `gradient_reversal/`, `fine_tune/`, `full_retrain/` stubs (`full_retrain` → `min_hardware: gpu`); all disabled. **Task 5.3:** Discovery via entry-point group `lethe.strategies` + package allowlist; duplicate names → refuse to start; build-time hash-pinned installs. **Task 5.4:** Job-spec build + JSON Schema validation in the control plane between spec construction and insert; failure returns to requester. **Task 5.5:** Hardware-aware routing: GPU-required job with no eligible GPU worker → `422` at the API naming the missing capability; claim predicate also refuses CPU workers. **Task 5.6:** `evaluation/` module in the worker runtime (platform-owned, not a plugin). **Task 5.7:** Conformance suite: no network, no subprocess, no forbidden APIs during `plan`/`execute`.

---

## 6. API, Auth, RBAC & Safety Rules

- `POST /v1/auth/login` → JWT (HS256, `iss`/`aud`/`exp`/`iat`, ≤ 8 h). **No refresh endpoint** (would be a new session mechanism → stop-and-ask).
- One central route→role table; Fiber route registration goes through a registry that requires (auth chain, role, body cap); boot fails on any gap. Separate middleware chains for user JWT and worker token.
- Privileged use-cases re-check role internally. Actor identity only from the principal; DTOs never carry `requested_by`, `approved_by`, `role`, `status`, `worker_id`, `lease_owner`, `guarantee`, `forget_seq`.
- **Approval transaction:** row locks on repair, model, dataset head; re-validate policy; `current_version_id == base_model_version_id` else `409 base_moved`; rollback safety; guarantee ≥ required; promote candidates; audit in the same transaction.
- `bootstrap-admin` subcommand (password from env/prompt; refused if an admin exists); last-admin protection; `system` user has NULL hash and can never authenticate or approve.
- Idempotency: `Idempotency-Key` scoped `(user,key)` with body hash.

### 6.1 Fiber hardening profile (maps SEC-API rules; prove each by test against the pinned version — don't assume framework behavior)

| Rule | Fiber/fasthttp implementation |
|---|---|
| Buffer reuse (fasthttp) | `Immutable: true`; copy any value (`Params`, body, headers) that outlives a handler; `fiber.Ctx` never leaves `api`/`workerapi`; use cases get `context.Context` (`c.UserContext()`) and typed DTOs |
| SEC-API-01 strict decode | Own `decodeStrict` helper: check `Content-Type`, `json.Decoder` with `DisallowUnknownFields`, exactly one value, bounded depth/size; do not use `BodyParser` directly |
| SEC-API-02 body caps | Global `BodyLimit` = JSON ceiling; **mandatory per-route cap middleware** driven by the route registry; upload routes use `StreamRequestBody` with a counting+hashing reader that enforces the route cap and actual length (lying `Content-Length`) |
| SEC-API-04 timeouts | `ReadTimeout`, `WriteTimeout`, `IdleTimeout`, `ReadBufferSize` (header cap), bounded `Concurrency`; min-throughput enforcement in the upload reader (slowloris) |
| SEC-API-07 errors | Custom `ErrorHandler` = the central mapper (`code`, safe `message`, `request_id`); no internals/SQL/paths/IDs |
| SEC-API-09 CORS | Off in prod; dev exact-origin allowlist; never `*`, never reflect `Origin` |
| SEC-API-10 headers | Own middleware (or configured `helmet`) emitting strict CSP, nosniff, no-referrer, `frame-ancestors 'none'`, HSTS when TLS, `no-store` on `/v1/*`; verified by header test |
| SEC-API-11 rate/proxy | `limiter` per login/worker token/repair create/upload with in-process fallback; `EnableTrustedProxyCheck` + `TrustedProxies` (= `TRUSTED_PROXIES`) + `ProxyHeader` |
| SEC-API-13 | `405` for unexpected methods (verify by test); never register `pprof`, `monitor`, `expvar`, swagger on the public listener |
| Recover/logging | Custom recover (no stack/args in logs, identifier only); `log/slog` access logger (route pattern, status, duration, request id, principal id; no query values/bodies/tokens); startup banner and `Server` header off |
| UI serving | `embed.FS` + `fs.Sub` through Fiber's filesystem handler with `Browse: false`; SPA fallback only for non-API `GET`; unknown `/v1/*` → JSON `404`; no `--ui-dir` in release builds |
| Net/http middleware | Avoid `adaptor` shims unless reviewed |
| Tests | `app.Test` with an explicit timeout; `-race`; every middleware-order and header assertion is a test |

Middleware order: request-id → recover → security headers → access log → CORS (dev only) → rate limit → authn chain → role guard → body cap/strict decode → handler. TLS terminates at a trusted reverse proxy or via Fiber's native TLS (HTTP/1.1 only) — see `lethe.md` §17.

**Task 6.1:** Auth package, middleware, login (uniform path, dummy hash, throttling, hashing semaphore). **Task 6.2:** Route registry + role table + completeness test. **Task 6.3:** SoD at handler **and** DB CHECK, each tested with the other disabled. **Task 6.4:** Fiber profile above, each row backed by a test. **Task 6.5:** Worker create/revoke/rotate (token shown once), strategy enable/disable endpoints (admin). **Task 6.6:** `POST /v1/model-versions/{id}/promote` (admin, promoter ≠ experiment creator, audited).

---

## 7. Scheduler & Reliability

Goroutine (owned, cancelled on shutdown) ticking every 15 s with an **injected clock**; first sweep runs at boot.
1. **Stale sweep:** `running` and `last_receipt_at < now − 90 s` → `stale`; then `retry_count < max_retries` → `queued` with `retry_count + 1`, keep `checkpoint_uri` (resume, not restart); else `failed` with `error_code` set.
2. **Max-runtime sweep:** `running` past its type's `max_runtime_ms` → `failed` (`max_runtime_exceeded`), audited, lease released — even with fresh heartbeats.
3. **Admission (request-time, not tick):** count `queued + running` per backend vs configured limit (dev: 1) → `429` with a clear message.
4. **Retention GC** (dev filesystem backend only): delete artifacts/checkpoints past `expires_at`; the control plane never deletes artifacts in hosted mode.
5. No boot-time queue reconciliation needed: the jobs table is the queue.

**Task 7.1:** Scheduler with fake-clock tests (stale → retry/resume, exhausted → failed, max-runtime kill). **Task 7.2:** Concurrent duplicate submit → single job row (`dedup_key`). **Task 7.3:** Admission test: at limit → `429`, not queued. **Task 7.4:** Claim test: two workers racing one job → one winner (`SKIP LOCKED`), loser gets nothing; zombie `complete` after reclaim → `409`.

---

## 8. Phase-by-Phase Build Checklist

### Phase 0 — Local-only skeleton, CPU only
- [ ] §1 bootstrap done; CI gates green; boot refuses missing/weak secrets
- [ ] Migration 0001 + roles/grants; audit tamper test as `lethe_app` passes
- [ ] Auth, RBAC, route registry; all three roles testable via curl; JWT negative suite
- [ ] Registries with optimistic-concurrency version writes (race test → one `409`)
- [ ] Fiber profile (§6.1) tests: strict decode, body caps, headers, error mapper, `405`/JSON `404`
- [ ] Worker routes: claim/heartbeat/complete/fail with fencing; trivial sklearn worker (coefficients stored as safetensors, never joblib/pickle) reports capabilities; artifacts safetensors/JSON/Parquet only
- [ ] `/healthz`, `/readyz`; canary-secret test
- [ ] **Exit demo:** curl → project → toy dataset → train → `queued→running→succeeded`; checksum verified via API metadata (no URI returned)

### Phase 1 — Remote worker + SISA
- [ ] Migration 0002; strategy registration (disabled by default, immutable manifest), admin enable
- [ ] Scheduler reliability (§7); admission control; hardware-aware routing (`422`)
- [ ] Job-spec build + schema validation before claim; checkpoint write/resume; `kill -9` test (no duplicate side effects)
- [ ] Worker authz matrix (other worker's job, wrong attempt, cancelled, terminal, revoked); user-JWT vs worker-token separation
- [ ] SISA full implementation, real CPU timing test
- [ ] **Exit demo:** same pipeline on a remote box; survives `kill -9` via retry+resume; forged/revoked/zombie worker call rejected and audited

### Phase 2 — Unified repair lifecycle
- [ ] Migration 0003; lineage/tombstones with monotonic exclusion lists; `DataReader` (fails if exclusion unreadable); reintroduction rejected
- [ ] `repair_requests` API, resolver, `plan` policy (path/guarantee), platform evaluation (forget acc, retain acc, MIA, drift score)
- [ ] Approval gate: role + SoD (both layers), `base_moved`, concurrent approve/reject, rollback fail-closed, guarantee never upgraded
- [ ] Wording lint over UI strings and audit action names (`forget_applied`)
- [ ] **Exit demo:** forget → SISA → validated → evaluated → `pending_approval` → *different* admin approves (self-approval rejected in the same run) → version promoted; full audit trail visible

### Phase 3 — Observability + more strategies
- [ ] Loopback-only metrics (needs approval); `gradient_reversal`, `fine_tune`; `full_retrain` (`min_hardware: gpu`) refused on CPU-only pool
- [ ] Drift detector (ADWIN/KS) via `drift_check` job → `system`-requested repair; human admin approves

### Phase 4 (deferred)
Cloud/K8s launch adapters (require a documented security exception), multi-tenant RBAC, compliance reporting.

---

## 9. Testing Strategy

| Layer | Approach |
|---|---|
| Go handlers | table-driven, real Postgres, Fiber `app.Test` with explicit timeout, `-race` |
| Scheduler | fake clock; stale/retry/max-runtime/admission/claim-race deterministic |
| Orchestrator | mock backend; separate tagged integration test against the real `pull` backend |
| Worker security | authz matrix, revocation, payload bombs, manifest poisoning, zombie heartbeat, cross-worker access |
| Auth/AuthZ | JWT negatives, login uniformity, last-admin, `system` user, route/role completeness, SoD dual-layer, `base_moved` |
| Data integrity | `DataReader` property test (never yields tombstoned IDs; missing exclusion fails); rollback fail-closed; version-HEAD race → `409` |
| Artifacts/URIs | adversarial URI table + fuzz; `state.json` cross-lineage rejection; forbidden-API scan (pickle, `torch.load`, joblib, dill, marshal, `yaml.load`, `eval`, `exec`, `subprocess`, `shell=True`, `verify=False`) |
| API abuse | unknown fields, trailing data, oversize/lying Content-Length, deep nesting, ID bomb, control chars, duplicate IDs, upload abort/cleanup, idempotency cross-user |
| Logging/DB | canary-secret test at debug level; audit flood bounded; DB grants as `lethe_app` |
| Hardware routing | GPU job vs CPU-only pool → `422`, never queued |
| Contracts | shared JSON Schema fixtures validated on Go and Python |
| Python strategies | pytest on tiny synthetic data (generated at test time); assert forget-acc drop and retain-acc stability numerically |
| End to end | `scripts/demo.sh` in CI against compose with a **real worker** (no mocks) |

Never edit a security test's expectation or a mock to make it pass.

---

## 10. Immediate Next Actions (this week)

1. Review the resolved decisions in `lethe.md` §17 (v3.1) and the local profile in §11; override anything before scaffolding.
2. Scaffold per `instructions.md` §5; commit `.env.example`, CI skeleton, CODEOWNERS, ADR-0001, `AGENTS.md` pointer.
3. Write migration 0001 + roles/grants; run the audit tamper test first.
4. Lock `contracts/` schemas for the worker routes and the error-code catalogue; build the route registry and Fiber profile before any real handler.
5. Build the claim/heartbeat/complete path and the trivial worker against those contracts — contract-first, not the reverse.

---

## 11. Local Development Profile (single laptop, CPU only)

Goal: fresh clone → `make setup && make dev && make demo` passes with no manual secrets, no external services, ≤ 1 GB RAM (three processes: Postgres, control plane, worker). CI runs this exact path.

| Component | Choice | Why | Rejected / trade-off |
|---|---|---|---|
| Control plane | Go + Fiber v2 single binary (`go run` locally) | ~tens of MB RSS, instant start, agent-familiar API | `net/http` (more boilerplate; mitigated by the route registry); Fiber v3 deferred to an ADR after Phase 2 (stability to verify officially, newer Go required) |
| DB | Postgres, latest stable major (verify at scaffold), digest-pinned, bound to `127.0.0.1` | Dev = prod: roles/grants, `SKIP LOCKED`, JSONB; ~100–200 MB | SQLite (forks the test path, no grants), embedded Postgres (hard to pin) |
| Queue | Postgres claim | No extra container, one durability story | Redis (second service, outbound-rule conflict), NATS, in-memory |
| Object store | Local filesystem backend by default (`.data/`, dirs `0700`/files `0600`, refuses prod config); MinIO behind compose profile `s3` and in CI e2e from Phase 1 | Zero extra containers locally; S3 path and scoped credentials still tested | MinIO always-on (RAM, creds to manage) — parity covered in CI instead |
| Worker | Python via `uv`; **container by default** (non-root, read-only rootfs), plus `make worker-host` (host process, `--insecure-local`) for fast iteration | Hardening parity with a quick dev loop | Host-only (drifts from prod isolation) |
| Worker image | Slim, **no torch** (numpy, scikit-learn, pyarrow, safetensors, httpx, pydantic); torch-CPU image built only when a strategy needs autograd (Phase 3) | Small, fast builds | Torch by default (≥1 GB image, slow CI) |
| Reference models | Linear/softmax and small MLP, **serialized as tensors via safetensors** (e.g. coefficients + intercept); never joblib/pickle (SEC-ART-01) | SISA on shards runs in seconds on CPU; honors safe-format rule | sklearn's default persistence is forbidden |
| Frontend | None in Phase 0–1 (curl + `scripts/demo.sh`); Phase 2 Vite SPA, dev server on `127.0.0.1` proxying to the API (same-origin, no CORS), `make build-ui` embeds | Smaller early surface | Next.js (SSR, Node runtime) |
| TLS | Local: HTTP on loopback with `--insecure-local`. Hosted: trusted reverse proxy terminates TLS | No cert friction locally | Native Fiber TLS (HTTP/1.1 only); TLS-verify path tested in CI behind a proxy fixture with certs generated at test time |
| Secrets | `make setup` generates CSPRNG secrets into gitignored `.env` (`0600`) without printing; creates DB roles; `bootstrap-admin` prompts for the password; worker creation returns its token once into `.env.worker` | Smooth start with no default credentials | Committed dev defaults (forbidden, SEC-SEC-08). Agents never read these files |
| Observability | `slog` JSON to stdout (`docker compose logs`) | Nothing extra to run | Prometheus/Grafana/MLflow stay deferred (stop-and-ask) |
| Make targets | `setup dev worker-host test check demo down reset` (`reset` drops volumes and `.data/` after confirmation) | One entry point for every agent | Hot-reload tools (new dependency) |
| Versions | Pinned at scaffold by verifying registries (latest stable Go, newest Python minor the deps support, Postgres major) — never guessed | SEC-SUP-01 | — |

**Done when:** a fresh clone passes `make setup && make dev && make demo` on a clean laptop, unsigned or wrong-token worker calls are rejected during the demo, and the same path runs in CI.

---

*Implementation source of truth for Phases 0–3. Architecture rationale and failure-mode catalogue: `lethe.md`. Security rules: `security.md`. Conventions: `instructions.md`.*
