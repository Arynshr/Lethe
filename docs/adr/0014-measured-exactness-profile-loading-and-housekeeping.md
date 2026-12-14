# ADR-0014: Measured exactness for naive Bayes, profile loading, catalogue-driven parameters

Status: accepted by engineering delegation; human confirmation required at review (amends `lethe.md` §7.5 and SEC-DATA-09
for the paths named in `policy/numeric_exact.go`; CODEOWNERS covers `policy/`).

## 1. Naive Bayes may be stored `exact`, but only from measurement
`nb_decrement@1.1.0` declares `exact_unlearning: true`. The declaration alone never makes anything exact. After the
platform-owned candidate evaluation refits the reference on the exclusion-filtered data, the server stores `exact` only if
ALL hold: the strategy is in the platform table and version >= 1.1.0; the executed path is `nb_decrement`; the request is
`required_guarantee=any`; `ref.param_l2 <= 1e-9`; the holdout prediction divergence point and interval upper bound are
`<= 1e-9` with enough samples. Any doubt leaves `approximate` (fail-down). The change is one-way, candidate-only, audited
(`guarantee_established`, basis `numerical_equivalence`), in the evaluation-completion transaction.
- `required_guarantee=exact` is still never satisfied by NB: eligibility uses `policy.StaticExact` (SISA only).
- Trust: the evidence is worker-attested, exactly as SISA's declared path is. It is computed by a different job than the
  unlearn job, so one lying worker cannot both forge the path and the measurement. A compromised worker remains the
  accepted residual risk (security.md 1.3); the approval gate is unchanged.
- The tolerance is a code constant, not configuration. Float64 error on sufficient statistics is ~1e-12.
- `numerical_equivalence` is a weaker statement than SISA's bit-identical unaffected shards; the API exposes
  `guarantee_basis` (`declared_path | reference_evidence | none`) so the UI never presents them as the same thing.

## 2. A latent bug found while testing
On `hard_rule_failed` / `evidence_insufficient` the hook set the candidate model version to status `discarded`, which is not
a legal status (DB CHECK). The transaction aborted, so scenario S8 (retain regression ends the attempt with evidence kept)
never worked. It failed closed (nothing promoted) but never reached its designed outcome and no test covered it. Fixed by
using `DiscardCandidates`; covered by an integration test.

## 3. Evaluation profile loading
`configs/*.yaml` was never read (there is no YAML parser in the binary; adding one is a new dependency). The files now say so.
The profile is a strict JSON document loaded when `LETHE_EVALUATION_PROFILE_FILE` is set. Rules: unknown/missing keys
rejected; bounds equal the worker's; `retain_drop_max` may only be TIGHTENED (hard rule, ceiling 0.02); `default@1` is
immutable (changing a number requires a new version). The worker no longer pins `id=default, version=1`. Three copy-pasted
default profiles were collapsed into `config.DefaultEvaluationProfile()`; a test keeps `configs/evaluation-profile.json`
identical to it.

## 4. Catalogue-driven training parameters
`gaussian_nb` exposes only `seed` (catalogue version 2). The server validates every hyperparameter against the template's
`parameter_schema`; undeclared ones must be zero and are pinned to neutral constants for the worker wire.

## 5. Evidence report
`profile.reference_seeds` is always present (absent in the job spec meant 1). The UI shows the profile line and the
`reference_evidence` hint.

## 6. Demos
`make demo`, `demo-phase2`, `demo-phase3` and the old fault demo died at `409` on the train submit (they upload an unvalidated
safetensors dataset; datasets must now be validated Parquet). They were never in CI. Retired: `demo.sh`, `demo_phase2*.sh`,
`demo_phase3.sh` (their auth/fencing/claim/admission claims are covered by Go integration tests; drift is replaced by
`demo_drift.sh`). `demo_fault.sh` was ported (it is the only process-level kill -9 proof). CI now runs
`demo-drift` and `demo-fault`.

## Not done / follow-ups
- (done in the follow-up pack) SEC-ART-02 reader limits: see ADR-0016, `bounded_load`.
- `make demo-ui` is not added to CI: it needs Playwright browsers, which could not be exercised here.
- npm audit: the 8 moderates are one dev-only root cause (`minimatch` in eslint/typescript-eslint). Fixed releases are 1-5
  days old; re-triage after the 14-day window. Production tree: 0 findings; CI gates at `high`.
- `demo_lib.sh` duplicates `demo_evidence.sh`'s boot section on purpose (CI-gated file left untouched); fold them later.
