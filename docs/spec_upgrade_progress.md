# `spec_upgrade.md` MVP progress map

Last reconciled: 2026-12-04. The accepted scope is recorded in ADR-0006 and ADR-0007.

This map describes executable repository state, not just the presence of files. “Implemented” means the production
path exists and is covered by the normal unit/integration gate. The milestone exit demos remain a separate gate.

| Spec area | State | Current implementation / remaining gate |
|---|---|---|
| E1 contracts, migration, templates | Implemented | Contract v2 catalogues, migration 0005, immutable template/mode model fields and strict DTOs are wired in Go, Python and TypeScript. |
| E1 Parquet validation | Implemented | Upload queues a fenced `dataset_validation` evaluation; aggregate status is server-derived and training is gated on a valid head. Integration fixtures now follow this asynchronous lifecycle. |
| E1 CPU training and baseline | Implemented | Both numpy templates and standard/SISA modes are installed; successful training queues baseline evaluation and initial promotion requires it. |
| E1 read APIs and eligibility | Implemented | Template, evaluation-history and eligible-strategy projections are present; GPU-only stubs return structured ineligibility. |
| E2 justification and pre-check | Implemented | Closed categories, bounded probe, frozen profile, interval policy and statistical/policy category branching are wired into the repair lifecycle. |
| E2 candidate/reference evaluation | Implemented | Candidate jobs compute base/candidate/reference aggregates and the server derives hard/advisory rule states. Reference retraining creates no model version or artifact. |
| E2 evidence projection | Implemented | The allowlisted report assembles attempts, rules, comparisons and residual risks without rows, IDs, URIs or job payloads. |
| E3 approximate strategies | Implemented | Bounded gradient reversal and diagonal-Fisher v1 plugins are installed and registered disabled; SISA remains the only exact-capable path. |
| E3 attempt chains | Implemented | Root-linked attempts, canonical deduplication, budget, retry-source rules, eligibility and `base_moved` protection are present. Migrations 0006–0007 permit sibling repair attempts and pending dataset candidates while retaining one accepted child per parent. |
| E4 screens 1–9 | Implemented, locally verified | The embedded SPA covers authentication, workspace/data/train, models/evaluations, forget/rollback, repairs/evidence/approval, jobs, strategies and audit. Forget IDs are now file-only/count-only and strategy/training parameters are generated from server schemas. |
| E4 component/security gates | Implemented | Vitest covers guarantee/error rendering, GPU wording, count-only forget-file handling and schema controls. Dependency pins, CSP/static checks, TypeScript, build and lint run in `make check`. |
| E4 browser exit rehearsal | Locally passed; CI pending | `frontend/e2e/mvp-flow.spec.ts` (`make demo-ui`, needs `make serve`, `make worker-host`, `make demo-setup`) passed the full exit sequence on the real local stack, including sibling attempts and `base_moved`. It still needs a clean-checkout CI run before sign-off. `scripts/demo_evidence.sh` (`make demo-evidence`, in CI) is the Parquet evidence-first API exit demo. The legacy phase demo scripts predate Parquet validation and must not be treated as the evidence-first exit demo. |
| `make demo-setup` | Implemented | Against a running local stack it bootstraps the demo users and worker, registers/enables the three CPU strategies, generates clean/backdoor Parquet assets plus count-only input files, and writes credentials to gitignored mode-0600 files without printing them. |

## MVP acceptance

The application code for E1–E4 is present, and the real-stack browser exit sequence has passed locally. A clean-checkout
CI run of that browser gate and replacement of the legacy safetensors-based phase demos remain before MVP sign-off.
The normal `make check` gate must remain green.
