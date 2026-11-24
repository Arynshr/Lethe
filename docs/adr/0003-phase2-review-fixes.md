# ADR-0003 — Phase 2 review fixes (accepted)

Status: **accepted** (human-approved). Items 1–2 touch contracts/schema and are stop-and-ask under `instructions.md` §16.

## Decisions
1. **Worker failure retryability is a server-side contract.** `contracts/enums.json` gains `worker_fail_codes`; only
   `internal` is retryable. `/fail` with a retryable code re-uses the scheduler's `Reclaim` path (running→stale→queued
   with the checkpoint kept, or →failed when `max_retries` is spent). No new state-machine edge.
2. **Migration 0004** adds `repair_requests.submitted_count` (a count, never IDs). `/plan` requires
   `unknown + already_forgotten + forgotten == submitted_count`; a mismatch is `plan_denied (count_mismatch)`, a missing
   value (rows created before 0004) is `policy_indeterminate`. The server still cannot verify the split itself; a worker
   that lies about the split remains the accepted compromised-worker risk (approval gate + platform evaluation).
3. **`contracts/enums.json` gains `eval_metrics`** (range, integrality). Evaluation completion must carry exactly these
   metrics; violations fail the job as `invalid_result`. The Python worker mirrors the table (drift test).
4. **Candidate dataset objects are materialised at approval**, outside the approval transaction, only when the approval
   can succeed. Denied / infeasible / failed / cancelled / rejected repairs create no dataset-sized object. Residual: a
   race-lost approval can leave one deterministic object per repair; hosted mode needs a `datasets/` lifecycle review
   (documented gap, `deploy/README.md`).
5. **Dedup key** covers requester, required guarantee, backend and strategy; a replay reports the repair's real status; an
   earlier repair that already ended does not block a new attempt (key re-derived from the ended repair, bounded).
6. **Worker workdirs** are per `(job, attempt)`, created inside the cleanup `try`; startup sweeps leftovers; the loop
   survives any per-job error.

## Validation notes (added on acceptance)
- Item 2: split counts are worker-attested; the server only checks the sum. Accepted compromised-worker residual; the
  platform evaluation and approval gate are the compensating controls.
- Item 4: the orphan-object residual needs a `datasets/` lifecycle entry in `deploy/README.md` before hosted use.
- Item 1: `internal` is the only retryable worker code; any new code defaults to non-retryable.

## Moved to ADR-0004
Evaluation thresholds (`configs/*.yaml`), SPA approval screen, evaluation views, exactness-rule amendment.
