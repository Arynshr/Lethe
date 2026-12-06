# ADR-0009: Gaussian naive Bayes template with exact decremental removal (roadmap item 5, worker half)

Status: proposed; worker code delivered and tested, **platform wiring intentionally not enabled** (unreachable by default, SEC-FS-03).

## Context
Spec §13 lists exact-decremental templates. Naive Bayes is its own sufficient statistics (per-class count, sum, sum of squares),
so removing rows is a subtraction, with no gradient steps and no retraining.

## Delivered (worker-runtime)
- `lethe_worker/naive_bayes.py`: `fit`, `decrement`, `probabilities`; refuses to empty a class; finite/shape checks.
- `templates.py` (`gaussian_nb` in `train`/`probabilities`, bound 20 classes x 128 features = 5,140 <= 5,200 tensors), `models.py` (template ref literal).
- Tests: determinism, accuracy, `decrement` == retrain on remaining rows (atol 1e-9 on statistics and probabilities), class-emptying and bad-input rejection, evidence `baseline` incl. ROC-AUC, bounds.

## Not enabled (needs your decision and Go verification)
1. `contracts/model-templates.json` entry (`gaussian_nb@1`, `standard` only, schema `seed`, `var_smoothing`): not added, so no client can select it yet.
2. `control-plane/internal/registry/registry.go` validates `epochs`/`batch_size`/`learning_rate` for every template; NB needs template-specific parameter handling.
3. Strategy plugin `nb_decrement` (manifest v2, `compatible_templates: ["gaussian_nb@1"]`, `exact_unlearning: true`, entry point, conformance suite) importing the same math through the plugin common package (plugins depend on `ctx` only).
4. **Guarantee semantics:** the base exactness rule (lethe.md §7.5) is defined for SISA with bit-identical unaffected shards. Decrement matches retraining to float64 rounding, not bit-for-bit. Options: (a) define `exact` as "equal to the reference retrain within 1e-9 on statistics, verified by the platform evaluation", or (b) keep it `approximate`. Recommend (a) with the reference-retrain gap shown; needs your approval and a server-side rule change. Until decided, the stored guarantee must stay `approximate`.

## Consequences
No behaviour change for existing templates or the API. Worker suite: 145 passing, ruff and pyright clean. Go and integration paths unverified.
