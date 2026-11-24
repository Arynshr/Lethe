# ADR-0006 — Evidence-first repair lifecycle

Status: **accepted** (human approval recorded 2026-11-24; `spec_upgrade.md` A-1, A-3, A-4, A-6–A-9).

## Decision

Forget repairs gain a fenced `evaluate` pre-check between target-state resolution and strategy selection. The
control plane derives the outcome from aggregate, interval-valued evidence and the frozen evaluation profile.
Statistical categories (`poisoned_data`, `backdoor`) stop when there is no detectable influence. Policy categories
(`data_subject_request`, `licence_revoked`) proceed and retain that finding in their evidence report.

Candidate evaluation compares the candidate with the frozen baseline and an evaluation-only reference retrain.
The reference creates no model version or artifact and cannot be promoted. Rule states, validation status,
pre-check outcome and stored guarantee remain server-derived. Nothing is automatically promoted.

Attempts are linked `repair_requests` rows, limited to three per root. Infrastructure retries remain fenced job
retries and do not consume an attempt. The existing approval separation-of-duties and `base_moved` checks apply
unchanged.

## API, schema and audit

The four read routes and DTO extensions in `spec_upgrade.md` §7.3 are approved. Migration numbering uses `0005`
because `0004_repair_submitted_count` already exists. Aggregate-only audit actions and constant log events from
§7.5 are approved. The justification, metric, infeasible/error and eligibility catalogues are closed contracts.
The bounded `backdoor_probe` is approved and is valid only for `backdoor` requests.

## Security invariants

The control plane never reads dataset rows or runs model code. Sample IDs remain only in the in-flight request and
the existing `id_list` artifact. The worker returns aggregates only. Reference retraining is labelled as a
comparison, never proof, and never changes the stored guarantee.
