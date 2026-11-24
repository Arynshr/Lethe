# ADR-0002: Phase 2 repair lifecycle — assumptions and deviations

Status: proposed (needs human approval, instructions.md §6). Date: 2026-11-20.

## Context
Phase 2 adds forget/rollback repairs, platform evaluation and the approval gate on top of Phase 1. Several details the
specs leave open had to be decided; each is listed so a reviewer can accept or overturn it before merge.

## Decisions
1. **Row identity for forget.** Datasets are safetensors (Phase 0/1). A dataset may carry an optional int64 `ids` tensor;
   a sample ID is its canonical decimal string. Datasets without `ids` can only produce `infeasible (no_matching_samples)`.
   Parquet is deferred. The single `DataReader` hides this from plugins.
2. **Exclusion lists and id lists are JSON** (`{"ids":[...]}`), written by the API (`repairs/`) or by the worker. The worker
   may only write `models/` and `checkpoints/` (SEC-ART-06), so the cumulative `exclusion_list` lives under `models/<model>/<slot>/`.
3. **Derived dataset versions** keep the same data object under a new key (hard link in the dev backend; a server-side copy
   in the hosted backend), because `dataset_versions.uri` is UNIQUE. Created at repair creation, registered only on success.
4. **Slots for `unlearn` are allocated at `/plan`** (server-generated UUID keys, written into the job spec). Plan is the policy gate;
   infeasible/denied plans cancel the job and end the repair as `infeasible` with a code, audited (`repair_infeasible`/`plan_denied`).
   All-already-tombstoned → `infeasible (already_forgotten)` (no candidate is created for a no-op).
5. **Exact path is a platform constant per strategy** (`policy`: `sisa` → `sisa_unlearn`, min version 1.1.0). Guarantee is derived
   server-side (lethe.md §7.5) and additionally requires the worker's `exclusion_superset_verified`. SISA ships as **1.1.0**
   (new manifest; 1.0.0 stays registered but cannot unlearn). Base models need the seed/max_iter/n_original safetensors metadata
   that 1.1.0 training writes; Phase 1 models are refused for unlearning (`invalid_result`).
6. **One live repair per model** (partial unique index). Candidates fork the version chains, so concurrent repairs are refused (409).
7. **Chained evaluation job bypasses admission** (`SkipAdmission`): the request was admitted at creation; refusing its continuation would strand it.
8. **Uploads onto a chain with tombstones are refused** (`forgotten_id_reintroduced`, 409). The control plane never reads rows, so it cannot
   prove an upload omits forgotten IDs; a tombstone-aware scan job is future work (stop-and-ask).
9. **Evaluation reference set.** No separate holdout exists, so retained rows are the reference for "forget vs reference gap". MIA is a
   loss-threshold separability between forgotten and retained rows (weak signal). Thresholds are `policy.DefaultThresholds()` (advisory,
   never auto-approving); wiring them to `configs/*.yaml` is a follow-up.
10. **Promotion of trained versions** (`POST /v1/model-versions/{id}/promote`, lethe.md §17.1) is implemented here because forget needs a current base version.

## Consequences
New columns/tables: only `repair_requests`, `drift_events` and `jobs.repair_request_id` from the spec (migration 0003). New error codes:
`no_eligible_strategy`, `policy_denied`, `forgotten_id_reintroduced`. Contracts bumped to v1.1 (additive).
