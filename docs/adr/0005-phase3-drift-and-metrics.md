# ADR-0005 — Phase 3: drift pipeline and loopback metrics (PROPOSED — needs human decisions)

Status: **accepted for Phase 3** (human: "complete Phase 3"; threshold = configured default with a per-upload override).
Implemented with **option B** (rollback-based drift repair). Option A (retrain a candidate) is deferred: it needs new
approval-path code for model-only candidates that cannot be verified without a Go toolchain, in the most
security-critical area. Revisit after the Phase 3 exit demo passes in CI.

## Decisions taken
- **Drift repair = system-requested rollback** to the newest superseded version whose `applied_forget_seq` equals the
  dataset head's (SEC-DATA-06). No safe target, a moved base, or an already-open drift repair -> the event is recorded
  and **no repair** is created. Approval reuses the rollback rules (`base_moved`, SoD, admin-only); `system` never approves.
- **Threshold:** `LETHE_DRIFT_ALPHA` (default 0.01, bounds 1e-6..0.1); an operator may pass `alpha` on upload within
  those bounds. The server derives `triggered = p_value < alpha`; the worker only reports `drift_score` / `drift_p_value`.
- **No artifact slot** for drift jobs (metrics only), so no worker write outside `checkpoints/`.
- **Scope change to review (SEC-ART-06):** workers may now *read* `drift/` (batch input). The API writes `drift/`
  (already write-only). Update store policies and `deploy/README.md` accordingly.
- Metrics are computed at scrape time from DB aggregates (no in-process counters, no globals); families:
  `lethe_jobs{type,status}`, `lethe_repairs{type,status}`, `lethe_drift_events{triggered}`.

## Original proposal (kept for the record)

## 1. Drift pipeline (spec: `lethe.md` §4 "Drift", §16 `/drift-events`)
Flow: operator uploads a current batch -> `drift_check` job (worker runs `lethe_worker.drift.ks_drift` against the
head-dataset reference) -> server records a `drift_events` row -> if triggered, creates a `drift` repair with
`requested_by = system` -> admin (never `system`) approves.

| Piece | Proposal |
|---|---|
| Upload | `POST /v1/drift-events` (operator), streamed + hashed, key under `drift/` (API write-only, SEC-ART-06), new `job_spec` version `drift_check.v1` built from DB rows only |
| Worker | `drift_check` job: reads reference via `DataReader`, batch via safetensors; returns `drift_report` artifact + `score`, `p_value`, `features`, `triggered` (finite, range-checked) |
| Server | On `complete`: insert `drift_events` (same tx, audited). `triggered` -> create drift repair once per model while one is open (dedup_key) |
| Thresholds | `alpha` from `configs/*.yaml`; shown to the approver; never auto-approves |
| Policy | Replace `ErrIndeterminate // drift approval is Phase 3` with explicit rules: base_moved, SoD, system cannot approve |
| Tests | claim/complete fencing for `drift_check`; system requester cannot approve; duplicate trigger -> one repair; KS on both sides of the threshold |

**[DECIDE 1] What does a drift repair do on approval?** The specs say "post-repair drift score" but not the action.
- **A (recommended):** retrain a candidate on the head dataset via the train path, evaluate drift score on the batch,
  `pending_approval`, promote only on approval. Reuses existing train + approval code.
- **B:** roll back to the parent model version (existing rollback safety rules apply). Cheaper, but only useful if the
  parent predates the drift.

## 2. Loopback `/metrics`
- Separate listener on `LETHE_METRICS_ADDR` (loopback only; boot refuses anything else; absent from the public listener).
- In-process counters only (no DB queries, so no `sqlc` regeneration): `lethe_http_requests_total{route,class}`,
  `lethe_job_transitions_total{type,to}`, `lethe_admission_rejected_total`, `lethe_worker_auth_rejected_total`.
  Labels are enums/route patterns only: never IDs, users, emails, strategy text, sample data.
- Plain-text rendering, no new dependency, no outbound.
- **Needs** `docs/security-exceptions/NNNN.md` (rules SEC-API-13 / SEC-SUP-10; expiry <= 90 days, human approval).
  I will not create an approved exception myself (SEC-AGT-05 / §16).

## 3. Build order once decided
drift contracts + `drift_check.v1` schema -> upload route + registry/queue -> worker runner branch -> completion hook
+ `drift_events` -> system repair + policy -> metrics listener -> `demo_phase3.sh` (drift auto-repair; `full_retrain`
refused on a CPU pool).

## 4. Verification gap (read first)
The authoring environment has no Go toolchain, `sqlc`, pytest or network. Everything shipped so far in Go
(`ui.go`, policy table, registry ordering) is unverified. Run `make fmt lint test test-int` and fix failures before the
drift work stacks more Go on top.
