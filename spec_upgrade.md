# Lethe — Evidence-First CPU Unlearning Extension Specification (v2)

**Status:** Proposed. Requires human approval of the items in §5 before the affected work starts.
**Scope:** Extension of the existing Lethe control plane, worker runtime, strategy registry, repair lifecycle, approval gate, audit trail and (minimally) the React SPA.
**Target:** One CPU machine, real PostgreSQL, real control plane, real Python worker. MVP for project presentation first; future upgrades only after the MVP exit demos pass in CI.

---

## 0. How to Use This Document

1. **Precedence:** human instruction > `security.md` > `instructions.md` > `lethe_implementation.md` > `lethe.md` > this file. This file extends the base specs where they are silent. Where it conflicts with them, the base specs win unless the matching approval in §5 is granted and recorded as an ADR.
2. **MUST / MUST NOT** = merge-blocking. **SHOULD** = required unless the PR documents why not. Cite rule IDs (`SEC-*`) and requirement IDs from this file in PRs.
3. Contracts first: every wire change updates `contracts/` first, then Go, Python and TypeScript in one PR with a version bump (`instructions.md` §5).
4. Anything not specified here and not in the base specs is **stop-and-ask**. Do not assume.
5. Numeric limits and thresholds in this file are **tentative defaults**. They live in `configs/*.yaml`, are calibrated during E1–E2, and change by config-only PRs. They are never hardcoded and never changed after viewing a result to make that result pass.
6. This file's phases are named **E1–E3** and never collide with base Phases 0–4.

---

## 1. Objective and Positioning

Extend Lethe from an API-led repair orchestrator into a CPU-hosted lifecycle that can **justify, perform and defend** an unlearning action:

1. Train a bounded baseline model from an installed template on a validated Parquet dataset.
2. Freeze baseline evidence on fixed splits.
3. For a forget request, first **show that the forget set influenced the model** (influence pre-check), under a structured justification category.
4. Produce bounded CPU candidates with exact (SISA) or approximate (gradient reversal, diagonal-Fisher) strategies.
5. Measure each candidate against the frozen baseline **and a reference retrain** (evaluation-only oracle), with bootstrap confidence intervals.
6. Present one decision-evidence report to a different admin, who approves or rejects. No automatic promotion.

**Honest framing (mandatory in docs, UI and presentation):** retraining from scratch without the forget set is the *gold standard*, and on toy CPU models it is cheap. Lethe uses it **only as an evaluation reference**, never as a repair path, never promotable. Unlearning strategies are justified as the *cheaper approximate path whose gap to that reference is measured and shown*, and as the path that scales to models where retraining is not affordable. Lethe does not claim certified or independently verified exactness. The stored guarantee is derived only by the base exactness rule (`lethe.md` §7.5) and is never upgraded by any evidence in this file.

---

## 2. Justification Model (the core defence)

A repair is defensible only if the following chain is shown for it. Each link is a requirement in §6.

| Link | Question an examiner asks | Answer produced by Lethe | Req |
|---|---|---|---|
| Why this request? | What is the basis? | Closed justification category (`data_subject_request`, `poisoned_data`, `backdoor`, `licence_revoked`); free-text `reason` stays DB-only | R-JUST |
| Did the data matter? | Did the forget set actually influence the model? | Influence pre-check on frozen sets with CIs; outcome `influence_detected` / `no_detectable_influence` / `inconclusive` | R-PRE |
| Is there ground truth? | How do you know unlearning worked? | Planted label-flip and backdoor poison in demo/test data; attack success rate (ASR) before/after | R-POI |
| Compared to what? | How close is the result to truly never having seen the data? | Reference retrain on the exclusion-filtered dataset; metric gaps and prediction divergence to it | R-ORA |
| Is the result statistically meaningful? | Is that delta noise? | Seeded bootstrap CIs; pass/warn/fail decided on intervals, not point deltas | R-STAT |
| Why not just retrain? | Why unlearn at all? | Reference is evaluation-only; gap, runtime and guarantee shown side by side | §1 |
| What are the residual risks? | What does this not prove? | Enumerated residual-risk codes in the report | R-EVID |

The pre-check is a **justification gate for statistical categories** (`poisoned_data`, `backdoor`) and an **evidence annotation for policy categories** (`data_subject_request`, `licence_revoked`), where the basis is legal/contractual rather than statistical. Absence of measurable influence is never reported as proof of absence.

---

## 3. Stage Overview

| Stage | Contents | Gate |
|---|---|---|
| **MVP** (maximum feature set) | E1 foundations → E2 evidence engine → E3 approximate strategies and attempts → **E4 browser UI** | Each milestone's exit demo passes in CI before the next starts |
| **Future upgrades** | §13, non-substantial additions on the same architecture | Start only after E3 exit demo passes in CI and the human approves the specific item |

**Dependency gate (hard):** base Phases 0, 1 and 2 exit demos MUST pass in CI first. This extension assumes working: worker REST protocol with fencing, scheduler, SISA exact path with shard provenance, `DataReader`, `repair_requests` lifecycle, platform evaluation (forget/retain/holdout accuracy, MIA), approval gate with SoD, audit. If SISA training does not already record shard provenance for the model version, E1 adds it under the `training_mode` contract (§6.1). The base Phase 3 items **drift detection, drift routing, metrics endpoint, `fine_tune`, `full_retrain`** stay in base Phase 3 and are untouched here; only `gradient_reversal` (as a working strategy) is pulled forward (CE-2).

```mermaid
flowchart TD
    A[Sign in] --> B[Create project and model with template + training mode]
    B --> C[Upload Parquet dataset version]
    C --> D[Worker validation job]
    D -->|invalid| E[Aggregate validation report, version stays candidate]
    E --> C
    D -->|valid| F[Train job: bounded CPU template training]
    F --> G[Baseline evaluation job on frozen val/test]
    G --> H[Admin promotes initial version, baseline evidence required]
    H --> I[Approved model]
    I --> J[Forget request with justification category]
    J --> K[Resolver: head dataset, base model, forget set]
    K --> L[Influence pre-check job]
    L --> M{Outcome + category policy}
    M -->|no_detectable_influence and statistical category| N[infeasible: no_detectable_influence]
    M -->|influence_detected, inconclusive, or policy category| O[Strategy eligibility filter, server authoritative]
    O --> P[Unlearn job: SISA, gradient reversal, or diagonal-Fisher]
    P --> Q[Candidate evaluation job: base vs candidate vs reference retrain, CIs, ASR]
    Q --> R{Hard rules}
    R -->|fail| S[infeasible: hard_rule_failed]
    R -->|pass or advisory only| T[pending_approval with evidence report]
    S --> U{Attempt budget left?}
    T --> V[Different admin approves or rejects]
    V -->|reject| U
    U -->|yes, operator retries with another eligible strategy or params| P
    U -->|no| W[Stop for review]
    V -->|approve| X[Revalidate and atomically promote, siblings become base_moved]
```

---

## 4. Conflicts With Base Specs and Their Resolutions

Defaults apply until the human says otherwise. Affected work does not start before confirmation (§5).

| # | Conflict | Resolution in this spec |
|---|---|---|
| CE-1 | Earlier draft banned repair-time retraining on CPU, but the oracle needs a retrain | Retrain exists **only** as the evaluation-only reference inside an `evaluate` job. It registers no model version, no model artifact, cannot be promoted by construction. `full_retrain` stays a disabled GPU-required stub |
| CE-2 | `gradient_reversal` is a base Phase 3 stub | A working version (new immutable version, registered disabled) ships in E3. The stub version remains registered, disabled |
| CE-3 | `instructions.md` §3 locks the pipeline order | Adds an **influence pre-check stage** between resolver and strategy selection. Requires ADR-0002 and human approval |
| CE-4 | Earlier draft allowed safetensors datasets and ingestion by the control plane | Datasets are **Parquet only**. The control plane never reads rows (`instructions.md` §2), so validation is a **worker `evaluate` job** (kind `dataset_validation`) |
| CE-5 | Earlier draft had versioned evaluation-profile tables and a repair-attempt table | MVP uses **one built-in profile in config** and **attempts as linked repair requests**. Tables deferred (§13) |
| CE-6 | Earlier draft used sklearn-style training and torch assumptions | Template trainers are **in-house numpy** with an explicit loss (cross-entropy + L2) shared by training, unlearning and the oracle. No torch (slim worker image, `lethe_implementation.md` §11). sklearn is not used by templates |
| CE-7 | Base thresholds (`lethe.md` §17) cover forget/retain/MIA only | Extended with ASR, influence margins and reference-gap rules (§6.10), still config-only and advisory except named hard rules |
| CE-8 | Earlier draft routed drift/regression/new-data events | Not in MVP. Only the invariant is kept: a metric drop or drift score never creates a forget request (tested) |
| CE-9 | UI work depends on a base SPA | The browser UI is a **mandatory MVP milestone (E4)**: the product is presented as a user in the browser, never from a terminal. If the base Phase 2 SPA shell does not exist, E4 stands it up under the base frontend rules. E1–E3 stay API-testable and demoable through `scripts/demo.sh` |

---

## 5. Required Human Approvals (stop-and-ask list)

Nothing below may be built until marked approved. Record approvals in the PR and the ADR.

| ID | Item | Why it is stop-and-ask |
|---|---|---|
| A-1 | ADR-0002 Evidence-first repair (pre-check stage, reference retrain, justification gate) | Deviates from locked pipeline (CE-3) |
| A-2 | ADR-0003 Model templates, training modes, numpy trainers | New concept, deviates from "trivial sklearn worker" |
| A-3 | Migration **0004** (§7.2): new nullable columns, CHECKs, one unique index | Migration beyond spec |
| A-4 | Four new routes (§7.3) and DTO extensions | New endpoints and role mappings |
| A-5 | New strategy package `fisher_diag`; new `gradient_reversal` version; manifest schema v2 fields | Plugin/strategy change |
| A-6 | New audit actions and log events (§7.5) | Audit changes beyond spec |
| A-7 | New contract enums: justification categories, metric catalogue, error/infeasible codes, strategy-ineligibility reasons | Contracts and error catalogue |
| A-8 | `backdoor_probe` input (feature indices, values, target class) | New data class (not PII; reviewed anyway) |
| A-9 | Whether zero-influence policy categories proceed (default: proceed, §6.5) | Policy decision |
| A-10 | Property-testing library for `DataReader` (already pending in `testing.md` §12) | New test dependency |
| A-11 | Frontend component test runner (Vitest proposed) | New dependency, base §12 |
| A-12 | E4 scope: nine screens (§10 E4), parameter-schema fields added to template and eligible-strategies DTOs, any list/get route the screens need that the base lacks, `make demo-setup` target, client routing approach (default: no router dependency) | New endpoints/DTO fields, new dependency question |
| A-13 | Browser e2e tool (Playwright proposed) for the automated user-flow test | New test dependency; if not approved, the manual user-flow check is the gate (§10 E4) |

**No new runtime dependency is introduced by the MVP**: numpy, pyarrow, safetensors, httpx, pydantic are already in the slim worker image. Bootstrap CIs and metrics are implemented with numpy. No chart library (CSS bars and tables only).

---

## 6. MVP Functional Requirements

### 6.1 Model templates and training modes (R-TPL)

The control plane exposes a read-only catalogue of **build-time-installed** templates. Clients never supply module names, paths, code, callbacks or environment values.

| Template (immutable name@version) | Task | Bounds (tentative) |
|---|---|---|
| `logreg_softmax@1` | Tabular binary/multiclass classification | features ≤ 128, classes ≤ 20, params ≤ 4,000 |
| `mlp_small@1` | Same | one hidden layer, ≤ 64 units, params ≤ 20,000 |

Each template declares: supported task and feature types, validated hyperparameter schema with server-enforced caps (epochs, batch size, learning rate, L2, seed), supported training modes, evaluation path, artifact format (safetensors tensors, JSON metadata), runtime and memory needs.

- **Training modes:** `standard` (single model) and `sisa` (shard models plus provenance state, per base SISA contract; shards ≤ 8). Template and training mode are fixed per model (`models` columns, §7.2); a later version cannot change them.
- **Fixed epochs, no early stopping** in the MVP. Only the `train` split influences parameters; `val` is for reporting only. This makes "an ID outside `train` cannot have influenced the model" structurally true (used in §6.5).
- Training is a normal fenced `train` job on a **head, validated** dataset version. Trained versions become `ready`, then `current` only through the existing admin promote route, which additionally requires baseline evidence (§6.4).
- Determinism: same template, dataset version, parameters and seed → same result where the algorithm permits (single-threaded numpy, seeded RNG from `ctx`).
- MLP gradients and per-sample gradients are hand-written numpy (bounded), not an autograd framework.

### 6.2 Dataset contract and validation (R-DATA)

**Format (MVP):** Parquet only, flat primitive types, read in bounded batches through `DataReader`. Reserved columns by convention:

| Column | Type | Rule |
|---|---|---|
| `sample_id` | string | unique, non-empty, ≤ 256 bytes, no control chars |
| `split` | string | exactly one of `train`, `val`, `test` |
| `label` | integer | in `[0, num_classes)`, every class present in `train` |
| all others | float32/float64 | features; finite only; count ≤ cap |

Upload remains the existing streamed route; the version is created `candidate`. **Upload completion enqueues a `dataset_validation` job** (DB-only, created_by = uploader). The worker validates and reports **aggregates only**: row count, split sizes, class balance, missing-value count, counts by error code. It rejects: missing/duplicate/empty/oversized/control-char IDs, an ID in more than one split, unsupported types, NaN/±Inf, bad labels, schema mismatch, row/feature/class caps exceeded, split below minimum size, and any ID in the lineage's cumulative exclusion set (`forgotten_id_reintroduced`, SEC-DATA-04).

The server records `validation_status` (`pending`/`valid`/`invalid`) and an aggregate `validation_summary` on the dataset version in the same transaction as job completion. A version that is not `valid` MUST NOT be promoted to head, trained on, evaluated against or repaired. Candidate dataset versions produced by forget repairs inherit `valid` from the server after the worker's superset-verified report. Raw rows and sample IDs never appear in logs, audit, metrics, results or dashboards.

### 6.3 Evaluation profile, metric catalogue, statistics (R-STAT)

**Profile (MVP):** one built-in profile `default` version `1`, defined in `configs/` (non-secret), copied into each evaluation `job_spec` at job creation. Job specs are immutable, so a profile is frozen per run by construction. Changing config affects only later jobs; historical results are never reinterpreted. The profile holds: selected metrics, thresholds, minimum sample counts, bootstrap settings, margins.

**Sets (fixed definitions):** forget set **F** = forget IDs ∩ `train`; retain set **R** = seeded bounded sample of `train \ F`; holdout **H** = `test \ F`. Forget IDs found only in `val`/`test` still become tombstones, are excluded from metrics, and are counted. Strategies read only **F and `train \ F`**; they never read `val` or `test` (no tuning on evaluation data). The sampling seed derives server-side from the chain root repair, so precheck, every attempt and the reference use identical F/R/H.

**Metric catalogue (closed, in `contracts/`):** accuracy, balanced accuracy, macro precision, macro recall, macro F1, log loss, per-class recall (≤ 20 classes), forget/retain/holdout accuracy and loss, `mia_advantage`, `asr`, influence gaps, reference gaps, prediction divergence, parameter L2 distance. Each metric declares range, required inputs and direction (higher/lower better). ROC-AUC is deferred.

**Naming grammar:** `<subject>.<set>.<metric>` with subject ∈ `base`, `cand`, `ref`; derived `delta.<set>.<metric>` (cand − base), `gap.<set>.<metric>` (cand − ref), `influence.<metric>`, `<subject>.probe.asr`. Interval values use suffixes `.ci_low`, `.ci_high`, `.n`. Unknown names, non-finite values, out-of-range values or `ci_low > ci_high` are rejected (SEC-WRK-05). Metrics are stored in the existing `metrics` table; no schema change.

**Statistics (worker-side, numpy only):** seeded percentile bootstrap, default B = 1000 (cap 2000), confidence 0.95; deltas vs base use a **paired** bootstrap on identical samples. Per-sample losses and predictions never leave the worker; only aggregate point/CI/n values are reported.

**Rule states (server-derived, never worker-supplied):** `pass` (interval fully satisfies the threshold), `fail` (interval fully violates), `warning` (interval straddles → inconclusive), `unavailable` (n below minimum, missing or invalid input). `unavailable` and missing metrics never pass. Point estimates are always shown beside intervals; below `min_forget_n` the report labels the result **low evidence**.

### 6.4 Baseline (R-BASE)

On successful `train` completion the control plane creates a **baseline evaluation job** (`evaluate`, kind `baseline`) for that model version on frozen `val` and `test`. It reports the catalogue metrics with CIs. Promotion of an initial version requires: validated dataset, succeeded train job, succeeded baseline evaluation with sufficient evidence, admin role. Training-split metrics alone are never a baseline. Baseline metrics are append-only and read through the evaluation-history route (§7.3).

### 6.5 Justification and influence pre-check (R-JUST, R-PRE)

**Justification (required on forget creation):** closed enum `data_subject_request | poisoned_data | backdoor | licence_revoked`. `reason` remains optional free text, DB-only, operator/admin-visible, never logged or audited. `backdoor_probe` is accepted **only** for category `backdoor` and is required there: ≤ 16 feature indices, values, one target class; schema-validated, bounded, stored on the repair row.

**Pre-check job** (`evaluate`, kind `influence_precheck`), run after the resolver and before strategy selection, on the **base model**, using F, R, H. It reports counts and intervals for base accuracy/loss, loss and accuracy gaps, and a bounded ephemeral reference retrain on `train \ F`. Primary attribution is paired base-versus-reference prediction divergence on H, or paired ASR change on the same triggered rows for `backdoor`. The reference uses the originating template, parameters and seed; pre-check and candidate evaluation share a cache entry only when base version, forget-set digest, parameters, seed and effective retained training bytes match. The reference creates no model version or promotion path.

Membership evidence is signed `P(member | F) − P(member | H)`, with a threshold fixed from the base model's retained losses and the holdout member rate reported beside it. A shared threshold can move both rates when model losses shift globally; the signal is weak supporting evidence, not proof.

**Outcome (server-derived by pure policy from reported metrics and profile margins):**

| Outcome | Condition (tentative margins in config) |
|---|---|
| `influence_detected` | paired reference effect CI lower bound > configured margin (for `backdoor`, paired base-minus-reference ASR lower bound > 0) |
| `no_detectable_influence` | no forget ID in `train` (structural), or for non-backdoor statistical requests a paired divergence upper bound ≤ the versioned `divergence_margin` **and** CI half-width ≤ that margin |
| `inconclusive` | anything else, including an unattributed backdoor probe, unavailable reference, insufficient n or insufficient precision; flag `low_evidence` |

**Policy by category:**

| Category | `influence_detected` | `inconclusive` | `no_detectable_influence` |
|---|---|---|---|
| `poisoned_data`, `backdoor` | proceed | proceed, flag `low_evidence` | repair → `infeasible`, `infeasible_code = no_detectable_influence`; no strategy runs |
| `data_subject_request`, `licence_revoked` | proceed | proceed, flag `low_evidence` | proceed, flag recorded in evidence (basis is legal/policy, not statistical) — **A-9** |

Unknown outcome or policy error → deny (`policy_indeterminate`, fail closed). Missing reference evidence yields `inconclusive` and is shown as unavailable. Retries in the same chain reuse the root's pre-check (same base, same F/R/H).

### 6.6 Planted poison and attack success rate (R-POI)

A **synthetic data generator** (test/demo tooling only, never shipped in the control plane or worker image) produces Parquet datasets at test time with:

- **Label-flip poison:** a configurable fraction of `train` rows with flipped labels.
- **Backdoor poison:** a fixed feature trigger (a few features set to fixed values) paired with a target class on a configurable fraction of `train` rows.
- Known poison IDs held by the generator only, passed to the API as the forget set in demos/tests. They are synthetic, never echoed, never written to a file whose name contains an ID, and the temp file is deleted after submission. CI scans logs for them.

**ASR (attack success rate):** fraction of non-target-class samples in H that are predicted as the target class after the probe trigger is applied. Computed for base, candidate and reference. It is meaningful only when the trigger is known; in production the operator supplies a *suspected* trigger via `backdoor_probe`, and the report says so. Poison planting is a **validation instrument for the demo and tests**, not a production feature.

### 6.7 Reference retrain oracle (R-ORA)

Inside the candidate evaluation job, the worker trains a **reference model**: same template, training mode `standard`, hyperparameters, seed and initialization as the base model's originating train job, on the **candidate dataset version** (exclusion-filtered through `DataReader`). Hyperparameters are resolved server-side from DB rows (base model version → artifact by `uri` → originating job → `job_spec`); if unresolvable, or dataset/params exceed caps, reference status is `unavailable` (visible, never silently skipped; code `resource_limit_exceeded` non-retryable when a cap is hit).

Reported: `ref.*` metrics, `gap.<set>.accuracy` (candidate minus reference) with CIs, `ref.holdout.prediction_divergence` (mean total variation between candidate and reference probabilities on H; the **primary** closeness measure), and `ref.param_l2` only when parameter shapes match (standard mode; undefined for SISA ensembles and weak for MLPs because of symmetry). ASR gap is reported when a probe exists.

Rules: the reference is **evaluation-only**; it creates no `model_versions` row, no model artifact, no promotion path; UI/API label it "reference retrain" and never describe it as proof of forgetting. A zero gap never upgrades the stored guarantee. It is recomputed per attempt (deterministic, bounded) to avoid a new artifact kind; caching is a future upgrade.

### 6.8 Strategy portfolio, matrix and eligibility (R-STRAT)

| Strategy | Version | `logreg_softmax` · standard | `mlp_small` · standard | `logreg_softmax` · sisa | `mlp_small` · sisa | Guarantee |
|---|---|---|---|---|---|---|
| `sisa` | existing | — | — | yes | yes | `exact` only if base §7.5 holds, else `approximate` |
| `gradient_reversal` | 1.0.0 (new) | yes | yes | — | — | always `approximate` |
| `fisher_diag` | 1.0.0 (new) | yes | yes | — | — | always `approximate` |
| `fine_tune`, `full_retrain` | stubs | disabled, `requires_gpu` | disabled, `requires_gpu` | disabled | disabled | n/a |

- **Gradient reversal:** bounded gradient ascent on F loss with fixed step count, learning rate and gradient-norm clipping. Steps and parameters are server-capped. A divergence guard (non-finite loss, or retain-train loss rising beyond a cap on `train \ F` only) fails the job; there is **no** data-dependent stopping on `val`/`test`.
- **Diagonal-Fisher forgetting:** damped influence-style step using a **diagonal** empirical Fisher estimated on a seeded bounded sample of `train \ F` (≤ `fisher_samples`), with clipping; optional seeded scrubbing noise scaled by the inverse Fisher, **off by default**, capped. Dense Hessian construction or inversion is forbidden in the MVP.
- Neither approximate strategy makes certification claims; SISA remains the only strategy that can store `exact`.
- Manifests gain data-only fields (manifest schema v2, A-5): `compatible_templates`, `compatible_training_modes`, `max_parameter_count`, parameter schema. New versions register `enabled=false`; an admin enables them (SEC-WRK-13). Manifests are immutable per `(name, version)`.

**Eligibility (server-authoritative):** filter by enabled and registered; template and training-mode compatibility; `required_guarantee` (an approximate path never satisfies `exact`); hardware (`cpu`); parameter caps; prior attempts in the chain. A client-supplied `strategy_id` is only a **preference** and cannot bypass any check. Ineligibility returns structured reason codes from a closed enum: `disabled`, `template_incompatible`, `training_mode_incompatible`, `guarantee_unmet`, `requires_gpu`, `already_attempted`, `parameter_limit_exceeded`. Reasons are codes with safe messages, no internals. `fine_tune` and `full_retrain` show **Requires GPU — unavailable on CPU** and are never queued (`422`, base §9.6).

### 6.9 Repair attempts and bounded retry (R-ATT)

Each semantic attempt is its own `repair_requests` row linked to a chain root (§7.2). No new workflow table.

- **Create attempt:** forget create DTO with `retry_of_repair_id`. The server resolves the root, copies base model version, base dataset version and the forget artifact from the root (never from the client), and rejects if the base moved.
- **Allowed sources:** an attempt in `pending_approval`, `rejected`, or `infeasible` with `infeasible_code = hard_rule_failed`. Never from `no_detectable_influence`, running or `completed` attempts.
- **Budget:** `attempt_no ∈ 1..3` (config). Beyond that `409 attempt_budget_exhausted`; the chain stops for operator review.
- **Dedup:** an `attempt_key` over (root, strategy identity, canonical parameters, seed) is unique; a repeat is `409 duplicate_attempt`. "Approved parameter change" in this MVP means operator-chosen values within server caps, recorded in `strategy_params` and visible in the report; the admin approves the resulting candidate through the normal gate.
- **Infrastructure retries** use the existing fenced job retry and do not consume an attempt.
- **Siblings:** several attempts may sit in `pending_approval` so the approver can compare them. Approving one moves the model head, so the others hit the existing `409 base_moved` check and cannot be approved; they are rejected or cancelled and kept as history.
- **Metric-chasing residual risk:** an operator can still tune parameters after seeing holdout results. Mitigations: attempt cap, frozen sets/thresholds, all attempts retained and shown to the approver, `attempts_total` in the report. This is documented, not eliminated.

### 6.10 Candidate evaluation and rules (R-CAND)

After the unlearn job, the control plane creates the candidate evaluation job (`evaluate`, kind `candidate`). It evaluates base, candidate and reference on the same F/R/H with the same definitions and thresholds, and reports CIs. The server derives rule states:

| Rule | Kind | Condition (tentative, config) |
|---|---|---|
| Required guarantee met | **hard** | approximate never satisfies `exact` |
| Lineage valid, `base_moved` clear, artifacts checksum-valid | **hard** | base specs |
| Evidence sufficient (n ≥ minimums, no `unavailable` on hard inputs) | **hard** | else repair `infeasible`, `evidence_insufficient` |
| Retain regression | **hard** | retain accuracy drop vs base ≤ 2 pts (interval fully violating → `hard_rule_failed`; straddling → warning) |
| Forget-vs-holdout gap | advisory | \|forget acc − holdout acc\| ≤ 5 pts |
| Signed MIA advantage | advisory | candidate forget-minus-holdout member rate ≤ 5 pts; show holdout rate and shared-threshold caveat |
| ASR (when probe) | advisory | paired `cand − ref` interval upper bound ≤ frozen `asr_gap_max` (default 5 pts); if the pre-check probe is unattributed, state is `unavailable`, never pass |
| Reference gap | advisory | holdout prediction divergence and forget-accuracy gap within config bounds |

A hard failure ends the attempt as `infeasible (hard_rule_failed)` or `(evidence_insufficient)` and keeps the evidence. Otherwise the repair moves to `pending_approval`. An unattributed backdoor probe leaves approval to the human, but the report states that backdoor removal is unverified. Advisory failures are visible and never auto-reject or auto-promote. Calibrate thresholds on synthetic data in E2; do not edit them to make a demo pass.

### 6.11 Decision-evidence report (R-EVID)

A read projection assembled by the control plane from DB rows (repairs, jobs, metrics). No new table, **no storage URIs, job payloads, sample IDs, `reason`, hashes or lease data**. Every field is an allowlisted DTO value.

| Block | Fields |
|---|---|
| `repair` | id, type, status, `attempt_no`, `attempts_total`, justification category, required guarantee, created_at, requested_by (id) |
| `model` | base and candidate model version ids, template name/version, training mode |
| `dataset` | base and candidate dataset version ids, aggregate split counts |
| `forget_set` | counts only: submitted, matched, in_train, unknown, already_forgotten |
| `profile` | profile id/version, thresholds, minimum n, bootstrap B and confidence, evaluation seed |
| `influence_precheck` | outcome, point/CI/n for each pre-check metric, `base.probe.asr` when present |
| `candidate` | strategy name/version, echoed allowlisted parameters, stored guarantee, `path_taken`, runtime_ms |
| `reference` | status (`available`/`unavailable`), constant caveat text (a retrain reference, not proof) |
| `comparison` | rows of metric × set with base, candidate, reference, delta vs base (point + CI), gap to reference (point + CI), threshold, state |
| `rules` | each rule: id, hard/advisory, state, observed, threshold |
| `residual_risk` | enum codes: `approximate_guarantee`, `weak_mia_signal`, `low_evidence`, `holdout_proxy`, `reference_not_proof`, `source_data_not_purged`, `backups_not_purged`, `operator_tuning_possible` |
| `attempts` | summary of chain: attempt_no, strategy, status, key metrics |
| `statement` | constant wording: "Influence removed from version X with guarantee G; source data not purged." |

The stored guarantee is shown verbatim; approximate results carry the visible badge (SEC-UI-08). Report text never says erased, deleted or compliant (SEC-DATA-08).

### 6.12 Trigger handling (unchanged from base)

Forget, rollback and drift behave as in the base specs. MVP adds only: forget requires justification and runs the pre-check. A threshold failure or drift score MUST NOT create a forget request (invariant, tested). New routing, labelled/unlabelled batch ingestion and drift/regression recommendations are future upgrades.

---

## 7. State, Contracts, Schema, API, Audit

### 7.1 Contracts first (A-7)

Add/version in `contracts/` before code: `train` job_spec v2 (template, training mode, parameters, seed); `evaluate` job_spec with `evaluation_kind` ∈ `dataset_validation`, `baseline`, `influence_precheck`, `candidate`; `unlearn` strategy parameter schemas; manifest schema v2; metric catalogue and naming grammar; justification-category enum; strategy-ineligibility reasons; infeasible/error codes (`no_detectable_influence`, `evidence_insufficient`, `hard_rule_failed`, `resource_limit_exceeded`, `strategy_ineligible`, `duplicate_attempt`, `attempt_budget_exhausted`, `template_incompatible`); log event names; evidence-report DTO; TypeScript types generated/validated from them. Shared fixtures in `tests/fixtures/` validated identically in Go and Python. Artifact kinds per job type are extended in the contract (e.g. `evaluate` registers no model artifact).

### 7.2 Migration 0004 (A-3; plain SQL, reversible, non-destructive)

| Table | Addition | Notes |
|---|---|---|
| `models` | `template_name`, `template_version`, `training_mode` (CHECK `standard`/`sisa`) | nullable; null → no eligible strategy (fail closed) |
| `dataset_versions` | `validation_status` (CHECK `pending`/`valid`/`invalid`), `validation_summary` JSONB (≤ 4 KiB, aggregate counts only) | set only by the server on job completion |
| `repair_requests` | `justification_category` (CHECK enum), `backdoor_probe` JSONB (≤ 1 KiB), `strategy_params` JSONB (≤ 4 KiB), `retry_of_repair_id` (FK to the chain root), `attempt_no` (CHECK 1–3), `attempt_key` (UNIQUE), `precheck_outcome` (CHECK enum, nullable) | unique index on (`COALESCE(retry_of_repair_id, id)`, `attempt_no`); `type_fields` CHECK extended so `forget` requires a category |
| `repair_requests.infeasible_code` | new allowed values | text, enumerated in contracts |

`lethe_app` grants are column-level where sensitive. All JSONB is schema-validated in code and size-bounded in DB. No column holds sample IDs. No other table or CHECK changes; job type CHECK (`evaluate` etc.) is unchanged, metric rows reuse `metrics`. The base model version → originating train job is resolved by joining `model_versions.uri` to `artifacts.uri` to `jobs`, with no new column.

### 7.3 Routes (A-4; all under `/v1`, central route/role table, strict DTOs)

| Route | Role | Purpose |
|---|---|---|
| `GET /v1/model-templates` | viewer | read-only catalogue with parameter schemas and caps |
| `GET /v1/model-versions/{id}/evaluations` | viewer | evaluation history and baseline metrics (allowlisted DTO) |
| `GET /v1/model-versions/{id}/eligible-strategies` | operator | strategies with eligibility and structured reasons |
| `GET /v1/repair-requests/{id}/evidence` | operator | evidence report (§6.11) including attempt chain |

DTO extensions (contract version bump): experiment/train creation (template, training mode, parameters, seed); repair creation (`justification_category`, optional `strategy_id` preference, `strategy_params`, `backdoor_probe`, `retry_of_repair_id`); dataset version response (`validation_status`, aggregate `validation_summary`); model response (template, training mode). Actor identity only from the principal; `precheck_outcome`, `attempt_no`, `guarantee`, rule states and chain root are never accepted from clients or workers. `limit ≤ 200`, cursor pagination, `Idempotency-Key` on creates, `202` for async creation, unknown fields rejected.

### 7.4 Worker protocol

No new worker routes. Existing claim/heartbeat/plan/complete/fail with fencing carry the new job kinds. Workers report only metrics, counts and artifacts within caps; **the server derives** pre-check outcome, rule states, guarantee and validation status. Result identifiers must equal the job's; artifact kinds enforced per job type; unknown kind/field → non-retryable `unsupported`. Hardware: all MVP jobs are `min_hardware: cpu`; GPU-required jobs are never queued locally.

### 7.5 Audit and logging (A-6)

New audit actions (per-action key allowlists: ids, counts, enums, category only; never IDs, `reason`, rows): `dataset_validation_completed`, `baseline_evaluation_completed`, `influence_precheck_completed`, `repair_attempt_created`, `candidate_evaluation_completed`, and existing `forget_applied`. `no_detectable_influence`, `hard_rule_failed`, `duplicate_attempt`, `attempt_budget_exhausted` and `strategy_ineligible` are audited. Audit rows are written in the same transaction as the state change; audit failure aborts it. New log events (constant messages in `contracts/`): `dataset.validated`, `evaluation.completed`, `precheck.completed`, `repair.attempt_created`, `repair.attempt_rejected`. Fields are identifiers and counts only.

---

## 8. Security and Hard Guards

- The control plane never executes model code, imports ML frameworks or reads dataset rows. Validation, pre-check, training, unlearning, evaluation and reference retrain run only on workers through fenced jobs.
- User content never selects a module, class, command, path, callback or network target. No arbitrary metrics, loaders or notebooks.
- Only safetensors, bounded JSON and typed Parquet. Forbidden APIs stay forbidden (pickle family, `torch.load`, joblib, `yaml.load`, `eval/exec`, `subprocess`).
- All worker reads go through `DataReader` with the exclusion list always applied; unreadable exclusion → job fails. The forget-set view reuses the existing forget-matching path used by SISA; if it is not exposed as a `DataReader` API, extend it with a property test (never yields tombstoned IDs outside the explicit forget selection; missing exclusion fails).
- Sample IDs never appear in logs, audit, errors, metrics, traces, temp names or DB columns. Per-sample losses and predictions never leave the worker. Canary test extended to cover pre-check, reference and evidence flows at debug level.
- Server-derived: outcome, rule states, guarantee, validation status. Worker-supplied versions of these are ignored/rejected.
- Thresholds, margins and sets are frozen in each job_spec; no re-interpretation under new config.
- Reference retrain registers no model version and no promotable artifact.
- Unknown template, strategy, metric, kind, enum, path or field fails closed. Policy errors deny (`policy_indeterminate`).
- Mandatory caps: rows, features, classes, parameters, epochs, steps, Fisher samples, bootstrap B, metric count, attempts, upload size, runtime. Reject rather than OOM.
- SoD, `base_moved`, rollback fail-closed, last-admin and system-user rules are untouched. Promotion always revalidates lineage and requires a different admin.
- Wording (SEC-DATA-08) applies to new UI strings, API docs, metric names, audit actions and report text; wording lint extended.
- Residual risks inherited and restated: approximate unlearning is not certified; MIA is weak; forget is logical (source data and backups not purged); a compromised worker can submit a bad candidate, mitigated by server-derived evaluation rules, approval and provenance.

---

## 9. Limits and Configuration (tentative defaults, `configs/*.yaml`)

| Area | Default |
|---|---|
| Dataset | rows ≤ 100,000; features ≤ 128; classes ≤ 20; `train` ≥ 100 rows; `test` ≥ 50 rows |
| Training | epochs ≤ 50; batch ≤ 512; params: logreg ≤ 4,000, MLP ≤ 20,000; shards ≤ 8 |
| Gradient reversal | steps ≤ 200; learning-rate and clip caps; retain-loss divergence cap |
| Fisher | `fisher_samples` ≤ 2,000; damping floor; noise off by default, capped |
| Evaluation | R sample ≤ 5,000; bootstrap B = 1,000 (max 2,000); confidence 0.95; `min_forget_n` = 10; metrics per job ≤ 512 |
| Influence | loss margin 0.02; paired prediction-divergence margin 0.02; MIA margin 0.02; ASR floor 0.10 |
| Rules | retain drop ≤ 2 pts; forget-holdout ≤ 5 pts; signed MIA ≤ 5 pts; paired candidate-reference ASR gap ≤ 5 pts when attributed |
| Attempts | ≤ 3 per chain |
| Concurrency | dev limit 1 job; admission `429` as base |

**Job budget:** per forget chain: pre-check 1 + (unlearn + candidate eval) × attempts ≤ 7 jobs, plus 1 baseline eval and 1 validation per dataset version. With dev concurrency 1 these are sequential; toy-scale jobs complete in seconds to minutes. Demos queue one scenario at a time and one scenario asserts the `429` path.

---

## 10. MVP Milestones

Each milestone ships tests in the same PR, a runnable unmocked demo, and passes in CI before the next starts. Later milestones re-run all earlier tests. Run `make check` at each step.

### E1 — Foundations: templates, validated data, baseline

**Build**
- ADR-0002/0003; contracts first (§7.1); migration 0004 (columns for E1 only may be split into its own migration commit).
- Template catalogue; numpy trainers for both templates; training modes `standard` and `sisa` (reusing base SISA provenance).
- Worker `dataset_validation` job; server-side `validation_status`; gate on promote/train/evaluate.
- Metric catalogue, bootstrap CI utilities, built-in profile, baseline evaluation job, promote gating on baseline evidence.
- `GET /v1/model-templates`, `GET /v1/model-versions/{id}/evaluations`, `GET /v1/model-versions/{id}/eligible-strategies` (reasons including `requires_gpu`).
- Synthetic generator for clean and planted-poison Parquet data (test tooling).
- Registered stub reasons: `fine_tune`/`full_retrain` visible as `requires_gpu`, never queued.

**Tests (examples):** contract fixtures both sides; template bounds and caps; determinism (same seed → same weights); numpy MLP gradient check on tiny data; Parquet validation matrix (every reject code, aggregate-only output, canary); bootstrap determinism and interval ordering; metric catalogue rejection of unknown/non-finite/out-of-range; promote refused without valid dataset or baseline; worker-supplied status fields ignored; eligibility reasons; GPU job `422`.

**Exit demo (API only, real worker, CPU):** upload a Parquet dataset → validation `valid` → train `logreg_softmax` (standard) and `mlp_small` (sisa) → baseline evaluation with CIs → admin promotes each → `GET …/evaluations` returns the baseline; an invalid dataset is rejected with an aggregate report; `fine_tune`/`full_retrain` return `requires_gpu` and never enter the queue.

### E2 — Evidence engine: justification, pre-check, ASR, reference, evidence report

**Build**
- ADR-0002 pipeline stage: justification enum, `backdoor_probe`, pre-check job and pure policy; category policy table; `infeasible (no_detectable_influence)`.
- Candidate evaluation job with base/candidate/reference, CIs, ASR, gaps, prediction divergence; server-derived rule states and hard/advisory handling.
- `GET /v1/repair-requests/{id}/evidence` and the report projection; residual-risk codes; wording lint extended.
- Run the engine with the **existing SISA path** as the first consumer (no new strategy yet).
- Calibrate tentative thresholds on synthetic data (config-only PRs).

**Tests (examples):** outcome policy table (every branch, unknown enum denies); structural zero-influence; small-n → `inconclusive`; ASR numerics on planted backdoor (base ASR high, SISA candidate low, tolerance set after calibration); label-flip precheck behaviour; reference never creates a model version or promotion path; reference `unavailable` on cap breach; rule states from intervals (pass/fail/warning/unavailable); hard failure → `infeasible`; evidence DTO allowlist (no URIs, IDs, reason, payloads); canary and sample-ID absence at debug level; audit rows and allowlists; wording lint; `precheck_outcome` and rule states rejected from clients and workers.

**Exit demo:** planted-poison dataset → train (sisa) → promote → forget request with category `poisoned_data` → pre-check `influence_detected` → SISA candidate → candidate evaluation with CIs, ASR drop and reference gap → `pending_approval` → evidence report readable → a different admin approves (self-approval rejected in the same run). A clean-ID forget under `poisoned_data` returns `infeasible (no_detectable_influence)`; the same under `data_subject_request` proceeds and records the flag.

### E3 — Approximate CPU strategies, bounded attempts, API-level full demo

**Build**
- Working `gradient_reversal` 1.0.0 and new `fisher_diag` 1.0.0 (disabled until admin enables), manifest v2, CPU-capable, bounded, with conformance checks (no network/subprocess/forbidden APIs).
- Attempt chain: `retry_of_repair_id`, `attempt_no`, `attempt_key`, budget, dedup, siblings and `base_moved` behaviour, chain view in the evidence report.
- Server-authoritative eligibility including `already_attempted` and `guarantee_unmet`.
- All UI work (forget form, strategy picker, evidence screen, badges, **Requires GPU — unavailable on CPU**) is delivered in **E4**. E3 exposes everything it needs through the API.
- `scripts/demo.sh` extended to the full MVP story.

**Tests (examples):** each strategy's bounded behaviour and divergence guard; Fisher uses diagonal only (no dense matrix, memory assertion); strategies never read `val`/`test`; approximate never satisfies `exact`; retry sources and budget; duplicate attempt; base mismatch; sibling approval → `base_moved`; admission `429`; metric drop never creates a forget request. UI tests belong to E4.

**Exit demo (CI, real worker, one CPU machine):** two flows. (1) Standard-mode model with planted label-flip + backdoor poison: pre-check → `gradient_reversal` attempt → `fisher_diag` attempt → approver compares both against baseline and reference, ASR before/after, CIs → approves one, the sibling becomes `base_moved` → audit trail complete. (2) SISA-mode model: pre-check → SISA exact candidate → reference sanity comparison → approval. A third attempt succeeds as the last allowed; a fourth is `409 attempt_budget_exhausted`; `fine_tune`/`full_retrain` refused; nothing auto-promoted.

---

### E4 — Browser UI (mandatory MVP milestone)

**Why mandatory:** the MVP is presented by a user working in the browser, not by narrating a terminal. E4 is a **client** of the stable E1–E3 APIs. It holds no policy, eligibility, threshold, guarantee or lifecycle logic: the server decides, the UI renders (`instructions.md` §9). Every server-side invariant stays enforced and tested at API level; UI tests prove only rendering and handling.

**Prerequisite:** E1–E3 exit demos pass in CI. If the base Phase 2 SPA shell does not exist, E4 first stands it up exactly per base rules: Vite static SPA, `embed.FS` serving, strict CSP, JWT in `sessionStorage`, no third-party scripts/fonts/analytics, exact-pinned dependencies, no router or UI-kit dependency unless approved (A-12).

**Screens (all required; header on every screen shows user, role, sign-out):**

| # | Screen | Roles | User actions | Shows | API (existing unless noted) |
|---|---|---|---|---|---|
| 1 | Sign in | all | Sign in, sign out | Uniform error on failure | `POST /auth/login` |
| 2 | Projects and models | operator, admin | Create project; create model by choosing template and training mode | Template catalogue with bounds | `/projects`, `/models`, `GET /model-templates` |
| 3 | Datasets | operator, admin | Upload a Parquet file | Streaming upload state; `validation_status`; aggregate validation report (counts, split sizes, class balance, error counts by code) | `/datasets` + streamed version upload |
| 4 | Train and jobs | operator, admin | Start training with template parameters and seed | Job status `queued/running/succeeded/failed`, attempt, bounded progress | `/experiments`, `/jobs` |
| 5 | Model versions | viewer+, admin promotes | View versions and lineage; open baseline; promote an initial version | Status chips, current marker, baseline metrics with intervals | model versions, `GET /model-versions/{id}/evaluations`, promote |
| 6 | Forget request | operator, admin | Choose justification category, optional reason, load ID file, supply backdoor probe when category is `backdoor`, submit | Count of loaded IDs only, never the IDs | `POST /repair-requests` |
| 7 | Repair detail | operator, admin | Read pre-check; pick a strategy; create another attempt; cancel | Pre-check outcome and intervals; eligible and ineligible strategies with reason codes; attempt chain and budget; **Requires GPU — unavailable on CPU** for `fine_tune`/`full_retrain` | `GET /repair-requests/{id}`, `GET /model-versions/{id}/eligible-strategies`, `GET /repair-requests/{id}/evidence` |
| 8 | Evidence and approval | operator (read), admin (decide) | Compare attempts; approve or reject | Base vs candidate vs reference tables with point and interval; ASR before/after; rules (hard/advisory) with states; stored guarantee badge; residual-risk list; constant statement; attempts timeline; server rejection codes (`self_approval`-style, `base_moved`) shown verbatim | evidence, approve, reject |
| 9 | Audit log | viewer+ | Read-only list | Actions such as `forget_applied`, approvals, rejections, with actor ids and resource ids | `/audit-logs` |

**Behaviour rules**
- Server strings render as text only; no HTML, markdown or auto-linking. Errors show `code` plus the safe message; `401` clears the session and returns to sign-in; `429` shows a retry-later message.
- **Forget form:** the ID file is read in browser memory (one ID per line; pre-checks for ≤ 10,000 IDs and ≤ 256 bytes each are UX only, the server re-enforces). The UI shows only the count and a remove-file control, never displays, logs or persists IDs, and clears them on submit, cancel, navigation and sign-out. Each submission carries an `Idempotency-Key`. Reason text is shown only to operator/admin.
- **Parameter forms** are generated from the closed parameter schema (integer/number with min, max, default; enum) returned by the template and eligible-strategies DTOs. Caps are never hardcoded in the client.
- **Strategy picker:** eligible strategies selectable; ineligible ones disabled with the server's reason codes; client preference is never authoritative.
- **Job progress:** bounded polling with backoff that stops at a terminal state. No websockets, SSE or new infrastructure.
- **Evidence visuals:** tables plus bars drawn with `<meter>` or SVG attributes. **No inline `style` attributes** (CSP forbids inline style). State chips use text and icon, never color alone. The approximate badge shows the stored guarantee verbatim; a result is never labelled exact by the client.
- Loading, empty and error states on every screen. Role-based hiding is cosmetic; the server re-enforces, and server rejections are displayed, not suppressed, so the demo can show them.
- Wording lint over all UI strings (no "erased", "deleted", "compliant"). Controls labelled and keyboard-operable (SHOULD).

**Contract and API additions (A-4, A-12):** template catalogue and eligible-strategies DTOs add a bounded `parameter_schema` and caps. No new write routes. If any list/get route the screens need (for example repair requests by model, model versions by model) is missing from the base, list it for approval before building; do not add silently.

**Build slices (each independently demonstrable; all required for the E4 exit):**
- **E4a:** shell, sign in, projects and models, datasets, train and jobs (screens 1–4).
- **E4b:** model versions, baseline, promote, forget request (screens 5–6).
- **E4c:** repair detail, evidence and approval, audit log, attempts, GPU/ineligible display, rehearsal polish (screens 7–9).
Slice order is for schedule risk only. Any descoping is a human decision, never silent.

**Setup outside the UI (`make demo-setup`, added under A-12):** bootstraps the first admin, creates `operator`, `admin_a` and `admin_b` through the admin API, creates the worker token, enables `sisa`, `gradient_reversal` and `fisher_diag`, and generates the synthetic demo assets (datasets D3 and D5, poison ID file, clean ID file, probe values) into a gitignored `.data/demo/`. Generated passwords go to a gitignored `0600` file and are never printed; agents never read it (SEC-AGT-02).

**Tests**
- Component tests (Vitest, A-11): role-based rendering; forget form never renders or stores IDs (canary-ID DOM scan) and clears them after submit; `sessionStorage` cleared on sign-out and `401`; error rendering is `code` plus safe message; guarantee badge verbatim from API fixtures; ineligible reasons and GPU label; schema-driven parameter form; bounded polling with fake timers; wording lint.
- Static and build gates: ESLint forbidden APIs (`dangerouslySetInnerHTML`, `innerHTML`, `eval`, `new Function`, `document.write`); no inline script or style; CSP header test; `dist` scan (secrets, `.env`, source maps); lockfile and pin checks.
- Browser e2e (A-13): the full user flow listed in the E4 exit criteria against the compose stack with a real worker. If A-13 is not approved, the same flow is executed manually on a clean checkout and the results are attached to the PR as the gate.

**Exit criteria (E4):** on a clean checkout (`make setup && make dev && make demo-setup`), a person completes the following end to end in the browser without `curl`: sign in, create model, upload dataset, train, baseline, promote, forget request with justification and probe, pre-check, two candidate attempts, evidence comparison, rejected self-approval, approval by a different admin, sibling `base_moved`, updated current model, audit entries, plus the negative cases. Every step uses toy-scale assets so each job finishes in seconds to about a minute under the dev concurrency limit of 1.

---

## 11. Verification Additions (on top of `testing.md`)

- All tests follow `testing.md`: injected clock and seed, no `sleep`, no real network, synthetic data generated at test time, real Postgres as `lethe_app`, no security test edited to pass, coverage floors on sensitive modules (policy outcome derivation, rule-state derivation, eligibility, transition function, `DataReader`, URI validation).
- Numeric assertions on the planted-poison data are **directional with tolerances** chosen after E2 calibration (ASR drops; retain accuracy stays within the hard rule; forget/holdout gap closes), seeded and reproducible. If an approximate strategy honestly fails on a model, the test asserts the failure is reported correctly, not that it passes.
- Fuzz/property: bootstrap interval invariants, metric validators, outcome policy with unknown enums, strict decoders for new DTOs.
- Fault: `kill -9` during pre-check/unlearn/candidate evaluation resumes without duplicate side effects; attempt creation races yield one winner.
- CI runs the E-stage `make demo` with a real worker; no mocked worker responses.

---

## 12. Prototype Validation Plan: Models, Synthetic Data, Acceptance

**Motive being demonstrated:** Lethe can (1) detect that a forget set influenced a model, (2) remove that influence with bounded CPU strategies, (3) measure the result against a reference retrain with intervals, and (4) **refuse** when the request is unjustified or the candidate is unsafe. All data is synthetic, seeded, generated at test time (SEC-DATA-12). No real or downloaded datasets in code, tests or CI. The generator is test tooling (`tests/`, `scripts/`), never shipped in the control plane or worker image.

### Synthetic datasets (Parquet, reserved columns per §6.2; fixed seeds; split train/val/test)

| ID | Name | Shape | Purpose |
|---|---|---|---|
| D1 | `blobs_clean` | 4-class Gaussian mixture, 20 features, ~6,000 rows (4,000/1,000/1,000) | Linear-friendly sanity set for `logreg_softmax`; clean control |
| D2 | `nonlinear_clean` | 2-class, 2 informative features on a nonlinear boundary + 18 noise features, ~6,000 rows | Shows `mlp_small` beats `logreg_softmax`, so the second template is justified |
| D3 | `blobs_backdoor` | D1 plus a backdoor: 3–5% of `train` rows get a fixed trigger (3 features pinned to fixed values) and the target label | ASR ground truth; trigger is known to the generator and supplied as `backdoor_probe` |
| D4 | `highdim_labelflip` | 2-class, 100 features, **400 `train` rows** (small n, high d), 10% of `train` labels flipped | Models can memorize, so membership/loss signals are measurable; the hard case for influence detection |
| D5 | `nonlinear_backdoor` | D2 plus the same trigger scheme | Backdoor on the nonlinear template |

Poison IDs are held by the generator only, passed straight to the API as the forget set and never echoed or written to a file whose name contains an ID; the temp file is deleted after submission and CI scans logs for them. Total data stays well under the CPU caps (§9) so every scenario runs inside the ≤ 1 GB local profile.

### Models under test

| Model | Modes | Used on |
|---|---|---|
| `logreg_softmax@1` | standard, sisa (4 shards) | D1, D3, D4 |
| `mlp_small@1` (hidden 32–64) | standard, sisa (4 shards) | D2, D4, D5 |

Base training uses fixed seeds, fixed epochs and no early stopping (§6.1). `standard` models test gradient reversal and Fisher; `sisa` models test the exact path. The reference retrain uses the originating hyperparameters and seed (§6.7).

### Scenario matrix (expected outcomes are directional; tolerances fixed after E2 calibration)

| # | Scenario | Setup | Expected, honestly reported |
|---|---|---|---|
| S1 | Backdoor removal, linear | D3, `logreg_softmax` standard, category `backdoor`, probe supplied; `gradient_reversal` then `fisher_diag` | Base ASR high; pre-check `influence_detected`; candidate ASR falls toward the reference value; retain accuracy within the hard rule; both stored `approximate` |
| S2 | Backdoor removal, nonlinear | D5, `mlp_small` standard; both approximate strategies | Same checks; the report may show one strategy closer to the reference than the other, which is the point of comparing |
| S3 | Label-flip poison | D4, `mlp_small` standard, category `poisoned_data` | Influence measurable via loss gap/MIA; forget-vs-holdout gap closes after the candidate; gap to reference shown with intervals |
| S4 | Exact path | D3 or D5 on a `sisa` model | Candidate prediction divergence to the reference is near zero, ASR matches the reference, stored `exact` only if the base exactness rule holds |
| S5 | Clean statistical control | D1 or D2, forget random **clean** IDs, category `poisoned_data` | `no_detectable_influence` only when paired reference divergence has an upper bound and half-width within the frozen divergence margin; otherwise `inconclusive` with `low_evidence` |
| S6 | Policy-category request, tiny set | Forget 1–5 IDs, category `data_subject_request` | Pre-check `inconclusive` or no detectable influence; request proceeds; report flags `low_evidence`; shows why small sets cannot be proven statistically |
| S7 | Mixed forget set | Half poison IDs, half clean IDs | Dilution visible in the pre-check intervals; candidate still evaluated; shows partial-poison behaviour |
| S8 | Hard-rule safety net | Aggressive `gradient_reversal` parameters (cap-level steps) | Retain regression → `infeasible (hard_rule_failed)`, evidence kept, operator retries with milder parameters (attempt 2) |
| S9 | Comparison and approval | S1 or S2 with two attempts pending | Approver sees both against baseline and reference; approving one makes the sibling `base_moved`; self-approval rejected |
| S10 | Governance negatives | Fourth attempt; `fine_tune`/`full_retrain`; ineligible strategy preference | `attempt_budget_exhausted`; `requires_gpu` and never queued; `strategy_ineligible` with reason codes |

### Calibration and robustness harness (offline test tooling, not a product feature)

Run S1–S5 over 5–10 generator seeds and poison fractions (for example 1%, 3%, 5%, 10%) to record: pre-check detection rate versus forget-set size and poison fraction; candidate ASR and retain-accuracy distributions; gap to reference per strategy. Use the results to set margins, thresholds and test tolerances (config-only PRs), and as the presentation's robustness evidence. Thresholds are never edited to make a scenario pass; if a strategy fails on a model, the report must show the failure.

### Acceptance criteria for "working prototype" (tentative, finalized after calibration)

| Claim | Evidence required |
|---|---|
| Influence can be detected | S1–S4 pre-check `influence_detected`; S5 returns no detectable influence |
| Unlearning removes the planted effect | Backdoor ASR drops substantially versus base and lands near the reference; label-flip forget/holdout gap closes |
| Utility is preserved | Retain accuracy drop within the hard rule on every approved candidate |
| Closeness to the gold standard is quantified | Prediction divergence and accuracy gaps to the reference, with intervals, in every evidence report |
| Exact vs approximate is honest | SISA stored `exact` only under the base rule; GR and Fisher always `approximate`, even at zero gap |
| System refuses appropriately | S5, S8, S10 behave as specified |
| Governance holds | Different-admin approval, `base_moved` on siblings, attempt cap, nothing auto-promoted |

### What this does not show (state it in the presentation)

Results on toy tabular models do not prove behaviour on large neural networks; the trigger is known only because we planted it; MIA is a weak signal; forget is logical, not a data purge; real public datasets are out of scope for the MVP and may be added post-MVP from local files supplied by the user, never downloaded by code.

---

## 13. Future Upgrades (post-MVP; non-substantial; each needs its own approval and tests)

| Item | Notes |
|---|---|
| Ridge/linear regression template (second task type) | Exact removal via sufficient statistics; adds regression metrics |
| Naive Bayes and kNN templates | Exact decremental updates |
| Newton-step certified removal for small convex models | Requires ADR relaxing the dense-Hessian ban behind a dimension cap |
| Multi-seed evaluation | Across seeds in addition to bootstrap CIs |
| Evaluation-profile versioning in DB and user-defined profiles | Closed declarative rule enums only; never an expression language |
| Repair-attempt table and attempt governance (separate parameter-change approval) | Replaces linked-repair attempts |
| Reference-retrain caching | Avoids per-attempt recompute (new artifact kind) |
| Model import (safetensors + provenance manifest) | Without a dataset-binding manifest: evaluate-only, stored as "influence unverified", exact guarantee and shard-dependent strategies blocked |
| Drift and performance-regression routing | Labelled/unlabelled batch ingestion, base Phase 3 KS detector, rollback or review recommendations; never an implicit forget |
| Tombstone-only repair | For policy categories with zero measurable influence |
| ROC-AUC and further metrics | Added to the closed catalogue |
| Evidence-report snapshot/export artifact | Immutable JSON export at approval time |
| Frontend beyond E4: chart library, guided wizards, admin screens (users, workers, strategy enable), accessibility audit | New dependencies, stop-and-ask |
| Hosted GPU `fine_tune` / `full_retrain` | Base Phase 3/4, separate worker image and security exception where needed |
| Job-budget aware scheduling | Beyond admission control |

---

## 14. Do / Do Not

**Do**
- Reuse the existing scheduler, worker REST protocol, fencing, audit, lineage, policy, evaluation and approval paths.
- Keep templates, strategies and metric implementations build-time installed and versioned.
- Derive outcomes, rule states and guarantees on the server.
- Show intervals, counts, unavailable evidence and failures honestly.
- Label the reference retrain as a reference, and approximate results as approximate.

**Do not**
- Accept or execute `.py`, notebooks, pickled objects, arbitrary metrics, callbacks or loaders.
- Present Lethe as supporting arbitrary ML/DL/RL models.
- Use the reference retrain as a repair path, register it as a model version or let it upgrade a guarantee.
- Trigger forgetting because a metric fell or drift was seen.
- Tune strategies or thresholds on `val`/`test`, or change thresholds after viewing results without a new config version.
- Add a second queue, workflow engine, serving stack, feature store, monitoring service, torch or other new dependency without approval.
- Expose sample IDs, raw rows, URIs, job payloads, secrets or worker internals in the UI/API.
- Claim erasure, deletion, compliance or certified exactness.

---

## 15. Definition of Done

The MVP is complete when: E1–E4 exit demos pass on one CPU machine using real PostgreSQL, the real control plane and a real Python worker; the full flow is operable through the API **and end to end in the browser UI by a user without a terminal**; at least two approximate CPU strategies and SISA are operational with measured gaps to the reference retrain; every forget carries a justification category and a recorded influence pre-check; ASR and bootstrap CIs appear in the evidence report; attempts are bounded; GPU-required actions are visible and cannot be queued; nothing is auto-promoted; all contract, security, integration, fault and UI gates pass; and the approvals in §5 are recorded.

---

## 16. Defence Cheat-Sheet

| Challenge | Response |
|---|---|
| Why unlearn instead of retrain? | Retrain is the measured reference, not a repair path. We show runtime, guarantee and the measured gap. Unlearning targets models where retraining is unaffordable; toy models are the controlled test bed |
| How do you know the data mattered? | Pre-check with CIs; `no_detectable_influence` blocks statistical justifications |
| How do you know it worked? | Planted poison with known IDs, ASR before/after, gap to the reference retrain |
| Isn't MIA weak? | Yes, labelled weak; it is one signal beside ASR, loss gaps and the reference |
| Is the delta noise? | Decisions use bootstrap intervals; small samples are marked low evidence |
| Is it exact? | Only SISA under the base exactness rule; everything else is approximate and stored as such |
| Can an operator game it? | Frozen sets and thresholds, attempt cap, all attempts shown, different admin approves; residual tuning risk is documented |
| Does it work on arbitrary models? | No. Two bounded templates, tabular classification; more via the future-upgrade list |
