# Lethe — Testing, Logging & Debugging Guide

> Mandatory for every agent and human. Sources: `security.md` (§15 tests), `instructions.md` (§6, §13, §14), `lethe.md`, `lethe_implementation.md`. Precedence as in `instructions.md` §0. Rule IDs (`SEC-*`) are cited where a test proves a rule.
> **Principle:** a feature is done when its tests prove the invariant, the failure path **and** the fail-closed path. Tests never mock the thing being proven, and no security test is edited to make it pass (SEC-AGT-06).

---

## 1. Test Layers

| Layer | Scope | Real deps | Runs | Gate |
|---|---|---|---|---|
| **Unit** | Pure logic: policy, state-machine map, URI validator, decoder, error mapper, config, redacting types, exactness rule, plugin math | None (fake clock, seeded RNG, no network) | every save; `make test` | PR |
| **Integration** | One component + real Postgres: handlers via Fiber `app.Test`, store/transition fn, scheduler, claim/fencing, grants, migrations | Postgres (compose) | `make test-int` | PR |
| **Contract** | `contracts/` JSON Schemas + `tests/fixtures/` validated identically in Go and Python; version-bump check | None | `make test` | PR |
| **Security** | Authz matrices, abuse suites, canary secret, forbidden-API/lint gates | Postgres | `make test-int` (+ static gates in `make lint`) | PR |
| **Fault / resilience** | `kill -9` worker, DB restart, lease expiry, clock skew, upload abort, disk limits (dev) | Compose stack, real worker | `make test-e2e` (subset on PR, full nightly) | Phase exit |
| **End-to-end** | `scripts/demo.sh` against the compose stack with a **real worker**; no mocked worker responses, no `subprocess` fakery | Full stack | `make demo` / `make test-e2e` | Phase exit |
| **Fuzz / property** | URI validator, strict decoder, `DataReader`, policy with unknown enums | None | PR smoke (≈60 s), nightly long | PR / nightly |

Proportion: many fast unit tests, a solid integration layer, few e2e tests that prove phase exit demos. Anything provable in unit/integration is not repeated in e2e.

---

## 2. Suite Configuration

### 2.1 Layout and selection
- **Go:** tests beside code (`_test.go`, table-driven). Integration tests carry build tag `integration`; e2e/fault tests tag `e2e`. Shared helpers live in `internal/testkit/` (test-only package: DB harness, fake clock, log capture, principals, factories) — not a `utils` dumping ground.
- **Python:** `worker-runtime/tests/` and `plugins/…/tests/` mirror the package. pytest markers: `unit` (default), `integration`, `e2e`, `slow`. Strategies also run the plugin conformance suite.
- **Frontend (Phase 2+):** tests colocated with components. Unit/component runner and any browser e2e tool are **new dependencies → stop-and-ask** (propose Vitest for unit; browser e2e optional).
- **Fixtures:** `tests/fixtures/` holds sample payloads shared by Go and Python; `tests/e2e/` holds scenarios. Test data is **synthetic and generated at test time** (SEC-DATA-12); no real data, no downloads.

### 2.2 Make targets (the only entry points)
`make test` (unit + contract, all languages) · `make test-int` · `make test-e2e` · `make demo` · `make fuzz-smoke` · `make lint` (includes static gates, §6) · `make check` (everything CI runs). Never invoke ad-hoc commands in PR instructions.

### 2.3 Determinism rules
- Inject clock, RNG, stores, HTTP clients. **No `sleep`**; advance the fake clock. Seeds come from one test seed (`LETHE_TEST_SEED`), printed on failure.
- Go: `-race` and `-count=1` always; explicit timeouts (`app.Test` timeout set, never default). Python: seeded RNG from `ctx`; no network (socket guard fixture).
- No test depends on order, wall-clock time, host paths, or leftover DB rows. Tests are parallel-safe unless marked.
- **Flaky tests are bugs**, fixed in the PR that exposes them. No retry-to-green, no quarantine lists.

### 2.4 Postgres harness (integration)
- Compose Postgres on `127.0.0.1`; roles `lethe_migrator` and `lethe_app` exist (created out-of-band by `make setup`).
- `TestMain` migrates a template database once as `lethe_migrator`; each test (or package) gets an isolated database/schema cloned from it and torn down afterwards. Application code under test connects as **`lethe_app`** so grant gaps surface.
- Migration tests: every `.up` applies cleanly in order, every `.down` reverses, and re-applying works.
- Real database only. SQLite is never used (no grants, no `SKIP LOCKED`).

### 2.5 Coverage and mutation of risk
- Security-sensitive modules (auth, policy, store transition function, URI validation, `DataReader`, route registry): **≥ 90 % statements, every branch of every decision table covered**. Elsewhere new code **≥ 80 %** (SHOULD).
- Coverage is a floor, not proof: every state-machine transition (allowed and illegal) and every route in the role table is enumerated by a test, not inferred from coverage.
- Never lower a threshold or exclude files to pass; report instead.

### 2.6 Time budgets
Unit ≤ 2 min, integration ≤ 8 min, PR e2e subset ≤ 10 min, nightly full e2e ≤ 45 min. A test exceeding its budget is split or moved down a layer.

---

## 3. Phase-Wise Test Plan

Each phase's exit demo passes **in CI** before the next phase starts (`instructions.md` §14). Items accumulate: later phases re-run all earlier tests.

### Phase 0 — Skeleton (CPU only)

| Layer | Must cover |
|---|---|
| Unit | Config: missing/weak/placeholder secrets refuse boot (SEC-SEC-07); redacting `Secret` never prints (SEC-SEC-03); JWT parser (HS256 pinned; `none`/wrong alg, expired, not-yet-valid, wrong `iss`/`aud`, tampered, lifetime too long); argon2id params/rehash, length 12–128; login uniformity (dummy hash path); `decodeStrict` (content-type, unknown fields, trailing data, depth/size); error mapper (no internals); state-machine map (every illegal transition rejected); optimistic-concurrency helper; URI validator table; checksum verify; safetensors loader limits; capabilities detection (CPU fallback, never assumes GPU) |
| Integration | Migration up/down; **grants as `lethe_app`** (audit UPDATE/DELETE/TRUNCATE and DDL fail, SEC-DB-02); route registry + role table completeness, unannotated route fails boot; RBAC matrix for viewer/operator/admin (`401` vs `403`); user-JWT vs worker-token separation; login throttling and hashing semaphore (`429`); last-admin and `system` user cannot authenticate; registries CRUD; **version-HEAD race → one wins, one `409`**; claim/heartbeat/complete with fencing (`409 stale_attempt` for wrong attempt, cancelled, terminal, other worker); duplicate submit → one job (`dedup_key`); idempotency same-key/different-body `409`, cross-user isolation; headers present on every response; unknown `/v1/*` → JSON `404`; unexpected method → `405`; per-route body caps and lying `Content-Length`; `/healthz`, `/readyz` (DB down → `503`); **canary-secret test** (§7.4) |
| E2E | Exit demo: curl → project → toy dataset → train → `queued→running→succeeded`; checksum verified via API metadata (**no storage URI returned**); wrong-token and user-JWT-on-worker-route calls rejected |

### Phase 1 — Remote worker + SISA

| Layer | Must cover |
|---|---|
| Unit | Scheduler on fake clock: stale at 90 s from **receipt time**, retry→`queued` with `retry_count+1` and checkpoint kept, exhausted→`failed`, max-runtime kill despite fresh heartbeats, admission `429`; hardware routing decision (GPU job vs CPU-only pool → `422`); job-spec build from DB rows + JSON Schema validation (bad spec never claimable); manifest immutability logic; atomic checkpoint writer (tmp → checksum → rename; corrupt checkpoint → `artifact_corrupt`, non-retryable); SISA numerics on tiny synthetic data (forget-acc drops, retain-acc stable, asserted numerically); plugin conformance (no network, no subprocess, no forbidden APIs); entry-point allowlist, duplicate-name refusal; `ctx` prefix escape |
| Integration | **Claim race** (N concurrent workers, one job → one winner via `SKIP LOCKED`); zombie `complete` after reclaim → `409`; worker authz matrix incl. revoked token (`401` immediately) and other worker's job; manifest poisoning (changed manifest rejected + audited; new version disabled by default); enabled-but-unallowlisted strategy → `400`, never queued; job-spec schema rejection is exercised with a train-allowlisted strategy so the test reaches schema validation; payload bombs (caps: result 256 KiB, progress 4 KiB, error 1 KiB, ≤ 16 artifacts, NaN/±Inf rejected); result IDs ≠ job's rejected; artifact kind per job type enforced; unknown job type/field → non-retryable `unsupported`; zombie heartbeat killed at max runtime; admission at limit → `429`, not queued; GPU job vs CPU pool → `422`, never queued |
| Fault / E2E | Second worker container (separate token/network) as the "remote box": same pipeline, then **`kill -9` mid-job → stale → retry → resume from checkpoint, no duplicate side effects**; forged/revoked/zombie worker call rejected and audited; control-plane/DB restart mid-job → leases re-evaluated, no lost job; skewed worker clock (bogus elapsed delta) cannot affect staleness; TLS verification path behind a proxy fixture (certs generated at test time); MinIO (`s3` profile) run of the train path with scoped credentials |

### Phase 2 — Unified repair lifecycle

| Layer | Must cover |
|---|---|
| Unit | Policy is pure and **fails closed** (error/nil/unknown enum → `policy_indeterminate`; fuzzed); exactness rule / guarantee derivation (`exact` only when §7.5 holds; never upgraded; `required_guarantee=exact` never met by approximate path); rollback safety (`applied_forget_seq == head forget_seq`, missing value → deny); exclusion list monotonic (child ⊇ parent); **`DataReader` property test** (never yields tombstoned IDs; missing/unverifiable exclusion → read fails); sample-ID validation (≤ 10,000, ≤ 256 bytes, control chars, duplicates, empty list `400`); wording lint over UI strings and audit action names (no "erased/deleted/compliant"; `forget_applied`) |
| Integration | Repair lifecycle per type; forget outcomes (all-unknown → `infeasible (no_matching_samples)`, partial → counts only, already-tombstoned → idempotent); `plan_denied` audited; reintroducing a tombstoned ID → `forgotten_id_reintroduced`; train only on head versions; **approval transaction**: SoD at handler **and** DB `CHECK` each tested with the other disabled, `base_moved` (`409`), concurrent approve/reject (one winner), replayed approve (no second promotion), approving cancelled/terminal repair, requester demoted later; candidates never current without approval; rejection discards; model promotion route (admin, promoter ≠ creator); upload abort/disconnect/oversize cleans partial objects and leaves no DB state; platform evaluation job registers forget-acc, retain-acc, MIA; `reason` visible only to operator/admin; responses never contain storage URIs, job payloads, hashes, lease data |
| E2E | Exit demo: forget → SISA auto-selected → spec validated → evaluated → `pending_approval` → a *different* admin approves (self-approval attempt rejected in the same run) → version promoted; audit trail complete; **sample-ID canary absent** from logs, audit, errors, metrics, temp names; if the SPA ships: smoke flow, approximate-guarantee badge visible, `dist` scan (no secrets, `.env`, source maps, SEC-UI-04) |

### Phase 3 — Observability + more strategies

| Layer | Must cover |
|---|---|
| Unit/Integration | Stub strategies register disabled and remain unable to receive train jobs even if enabled; `full_retrain` (`min_hardware: gpu`) refused on a CPU-only pool; drift detector (ADWIN/KS) on synthetic streams; drift event → repair with `requested_by = system`, `system` cannot approve; metrics endpoint (if approved) only on the loopback listener, absent from the public one |
| E2E | Exit demo: drift event auto-creates a repair; `full_retrain` refused on CPU pool |

### Phase 4 (deferred)
New launch adapters require a security exception and their own test plan before work starts.

---

## 4. Security Test Suite (map to `security.md` §15.1)

Run on every PR in integration/unit layers; none may be skipped. Required groups: route/role completeness · JWT negatives · login uniformity · middleware separation (user vs worker) · worker authz matrix · manifest poisoning · zombie heartbeat · SoD dual layer · `base_moved` and concurrent approval · last-admin and `system` user · decoder abuse (unknown fields, trailing data, oversize, nesting, ID bomb, control chars, duplicates) · upload abort/cleanup · idempotency · headers/`404`/FS traversal · **canary secret** · DB grants · `DataReader` · rollback fail-closed · guarantee/wording lint · adversarial URI table + fuzz · `state.json` cross-lineage rejection · forbidden-API scan · plugin allowlist/`ctx` escape · audit-flood bound · `dist` scan.

Adversarial URI table must include: percent/double-encoded traversal, `.`/`..`/empty segments, backslash, NUL, userinfo, query, fragment, wrong scheme/bucket, absolute path, prefix collision (`models/a` vs `models/ab`), Unicode/case-folding, very long keys.

---

## 5. Static Gates (part of `make lint`, count as tests)

- Forbidden APIs: pickle-family, `torch.load`, joblib, dill, cloudpickle, marshal, shelve, `numpy.load(allow_pickle=True)`, `yaml.load`, `eval`, `exec`, `subprocess`, `shell=True`, `verify=False`; Go `os/exec` import, `math/rand` for security.
- Raw `UPDATE … SET status` outside the transition function; `SELECT *` on sensitive tables; string-built SQL.
- `fmt.Print*` / `print()` for runtime output; `dangerouslySetInnerHTML`/`innerHTML`/`eval`/`new Function`/`document.write`.
- Frontend source files matched by `.gitignore` (clean CI checkouts must contain every locally compiled module).
- Wording lint; unannotated routes; `os.Getenv`/`os.environ` outside `config`.
- Pins/lockfiles, gitleaks, govulncheck, pip-audit, npm audit, image scan (`security.md` §15.2).
- `nolint`/`noqa` on security rules fails the PR unless an ADR is linked.

---

## 6. End-to-End Harness

- `scripts/demo.sh` drives the **real** compose stack (Postgres, control plane, worker container) through the current phase's exit demo using the public API only. Assertions are on API responses, job states, checksums/metadata and audit entries — never on internal files or URIs.
- Setup path under test is the same as a developer's: `make setup && make dev && make demo` on a clean checkout with generated secrets (agents never read them, SEC-AGT-02).
- Each scenario is independent, creates its own project/users, cleans up or runs on a fresh DB, and uses synthetic data.
- Fault scenarios (`kill -9`, DB restart, network cut) are scripted and assert **recovery outcomes** (resumed, no duplicate artifacts, correct audit rows), not timings.
- On failure the harness collects sanitized logs per service and the job/lease state (identifiers only) as CI artifacts. It never collects `.env`, tokens, DSNs or sample IDs.
- Concurrency limit is 1 in dev profile; e2e scenarios queue sequentially, and one scenario asserts the `429` path.

---

## 7. Logging Standards (runtime and tests)

### 7.1 Runtime rules (SEC-LOG)
- Structured JSON only (`slog` in Go; `logging` JSON formatter in Python). No `fmt.Print*`/`print()`.
- **Constant event message + fields**: e.g. `job.claimed`, `job.completed`, `job.failed`, `job.stale`, `job.retry_queued`, `job.max_runtime_exceeded`, `worker.auth_rejected`, `plan.denied`, `repair.approved`, `repair.rejected`, `artifact.corrupt`, `policy.indeterminate`, `admission.rejected`. The canonical list lives in `contracts/`; never interpolate user/worker strings into messages (SEC-LOG-04).
- Allowed fields: `request_id`, `user_id`, `worker_id`, `job_id`, `repair_id`, `attempt`, `route` (pattern), `status`, `duration_ms`, `code`, counts. Strings are length-capped with control characters stripped.
- **Never log:** `Authorization`/`Cookie`, request/response bodies, tokens, passwords, DSNs, env, config dumps, sample IDs, dataset rows, `reason`, emails, panic arguments (SEC-LOG-02).
- Levels: `error` = needs a human; `warn` = degraded but handled; `info` = lifecycle; `debug` = diagnostics (still secret- and ID-safe, tested).
- Every request carries a `request_id` (echoed in the error envelope) so a failing client call correlates to its log lines. Workers log `job_id` + `attempt` on every line of a job.
- Audit is separate from logs: same-transaction rows, per-action key allowlists, aggregated security events (SEC-LOG-05/07/09).

### 7.2 Capturing logs in tests
- Go: `testkit` installs a per-test `slog` handler writing to a buffer; helpers assert **event name + fields** (not message text) and that no forbidden field appears. Python: the JSON formatter is attached via the logging fixture; assertions use the same event/field helpers.
- Tests assert negative logging too: failed login logs no email or password; rejected worker call logs `worker.auth_rejected` with ids only; panic recovery logs identifier only.
- Log volume is asserted bounded for abuse tests (invalid-token and failed-login floods aggregate, SEC-LOG-09).

### 7.3 Audit assertions
Each state-changing integration test also asserts its audit row(s): action name (`forget_applied`, never wording implying erasure), actor, resource id, metadata keys ⊆ the action's allowlist, and that an audit write failure **aborts** the change (injected failure test).

### 7.4 Canary-secret test (SEC-SEC-05, SEC-LOG-02/11)
Generate random canaries at runtime for every secret slot (JWT key, DB password, object-store credentials, worker token, bootstrap password) **plus** a sample-ID canary, a `reason` canary and an email canary. Run representative flows — login success/failure, worker claim/complete, forget request, approval, errors, panics — at **debug** level. Assert none of the canaries appears in logs, responses, audit rows, error envelopes, job payloads or artifacts.

---

## 8. Debugging Essentials

### 8.1 Safe workflow
1. Reproduce with the narrowest command: Go `go test -run <Name> -count=1 -race -v ./<pkg>`; Python `pytest -k <name> -x`. Re-run with the printed `LETHE_TEST_SEED`.
2. Raise detail with `LETHE_LOG_LEVEL=debug` (safe by design; it never relaxes a check, SEC-FS-04). No debug endpoints, magic headers or `if dev` shortcuts, ever.
3. Correlate: take `request_id` from the failing response → grep service logs; for jobs follow `job_id` + `attempt` across control plane and worker.
4. Inspect state with `make logs [service]` and `make psql` (a wrapper that connects to the **test/dev** DB without printing credentials). Never run `cat .env`, `env`, `printenv`, `docker inspect`, `docker compose config` (SEC-AGT-02).
5. Fix the code, not the test. If a security test fails, stop and report; never edit its expectation or a mock.

### 8.2 Triage table

| Symptom | Likely cause | Look at |
|---|---|---|
| `409 stale_attempt` | Wrong `attempt`, job no longer `running`, cancelled, or lease reclaimed | `job.stale` / `job.retry_queued` events for the `job_id`; `jobs.status`, `attempt`, `lease_owner` |
| Job never claimed | Backend label mismatch, hardware hint mismatch, worker revoked, admission full | `workers` row (revoked, hints), `jobs.backend_type`/`required_hardware`, worker `worker.auth_rejected` |
| `422` on creation | GPU-required job with no eligible GPU worker | Registered workers' capability hints; strategy `min_hardware` |
| `429` | Admission limit (dev = 1) or rate limiter | `admission.rejected` event; `queued+running` count |
| `policy_indeterminate` | Missing/unknown policy input (fail closed) | `policy.indeterminate` event fields; inputs loaded from DB |
| `artifact_corrupt` | Checksum mismatch on read | Artifact checksum vs registered; partial write; never retry |
| Job stuck `running` | Worker died; sweep not run (fake clock in tests) | `last_receipt_at`, scheduler tick, clock advance in test |
| `base_moved` | Model head changed since the repair was created | `models.current_version_id` vs `base_model_version_id` |
| Worker won't start | Missing/weak secret, bad config, allowlist/duplicate plugin, TLS not loopback | Worker boot log (non-secret settings only) |
| Flaky test | Hidden clock/sleep/order dependency or shared DB state | Seed, parallelism, harness isolation; fix, don't retry |

### 8.3 Reporting
PRs list the exact commands run and the results; unverified items stay unchecked with a reason (`security.md` §15.3). Bug fixes start with a failing regression test. Logs pasted into issues/PRs contain identifiers only — never secrets, sample IDs, `reason` or emails.

---

## 9. CI Pipeline

| Stage | Contents | Blocks merge |
|---|---|---|
| 1 Static | gofmt/goimports, ruff, pyright strict, ESLint, golangci-lint (gosec), static gates (§5), lockfile/pin check, gitleaks, govulncheck, pip-audit, npm audit | yes |
| 2 Unit + contract | Go `-race`, pytest unit, schema fixtures both sides, fuzz-smoke (≈60 s) | yes |
| 3 Integration + security | Compose Postgres, roles/grants, full integration and security suites | yes |
| 4 E2E subset | `make demo` for the current phase on the compose stack with a real worker | yes |
| Nightly | Long fuzz (URI validator, decoder, `DataReader`, policy), full fault e2e (`kill -9`, DB restart), MinIO `s3` profile, TLS proxy fixture, image scan, gitleaks over full history | alerts; failures block next release |

CI uses SHA-pinned actions, read-only default permissions, no secrets for forks, no caches shared across trust levels (SEC-SUP-07). Any high/critical audit finding blocks merge.

---

## 10. Conventions

- Name tests as behavior: `rejects_self_approval`, `claim_race_has_one_winner`. One behavior per test; arrange–act–assert; table-driven where inputs vary.
- Prove each invariant at the layer that owns it, and each security rule **both ways** (rule holds; bypass attempt fails) — e.g. SoD at handler and DB, each with the other disabled.
- Tests use public contracts (HTTP, store interfaces), not private internals. Mock only external boundaries that are not under test (e.g. the backend interface in orchestrator tests); a mock is never used to satisfy a security test.
- New code ships with tests in the same PR; security-sensitive modules ship with their tests before review (SEC-AGT-13).
- New test-only dependencies (assertion/property/browser tooling) are stop-and-ask with justification. Prefer the standard library (`testing`, native Go fuzzing, `pytest` features); a property-testing library for the `DataReader` test is the one expected request.

---

## 11. Test Definition of Done

- [ ] Tests for the happy path, each failure path and the fail-closed path
- [ ] Phase exit-demo scenario updated if behavior changed; `make check` green locally
- [ ] Security tests for the change added; none weakened; no flaky or skipped tests
- [ ] Logging asserted (event + ids only); audit row asserted; canary test still passes
- [ ] No real data, secrets or sample IDs in tests, fixtures or CI output
- [ ] Contracts/fixtures updated on both sides with a version bump if the wire changed
- [ ] Time budgets respected; coverage floors met for sensitive modules

---

## 12. Assumptions and Gaps

- Frontend unit and browser-e2e tooling is unselected until Phase 2 approval.
- Property-testing library for `DataReader` needs approval; until then use seeded randomized table tests.
- Evaluation thresholds are tentative (`lethe.md` §17); tests assert their enforcement as advisory flags, not specific values.
- If any phase detail in the specs changes, this file and the phase exit criteria change in the same PR.
