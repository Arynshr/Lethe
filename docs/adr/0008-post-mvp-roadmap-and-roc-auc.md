# ADR-0008: Post-MVP roadmap and first item (ROC-AUC, exact macro-metric intervals)

Status: proposed — accepted by the human's delegation to the engineer; confirm at review. Activates only after the E4 exit demos pass.

## Context
`spec_upgrade.md` §13 lists post-MVP upgrades. Baseline evaluation bootstrapped macro metrics (balanced accuracy,
macro precision/recall/F1) over constant per-sample arrays, so their intervals had zero width and overstated certainty (R-STAT).

## Decision
Order by risk and value; each item needs its own PR, tests, and contract version bump:
1. **ROC-AUC + exact class-level bootstrap** (this ADR; worker + catalogue only, no schema/route change).
2. **Immutable evidence snapshot at approval** (JSONB write-once column + sha256, `GET …/evidence/snapshot`; needs migration + route approval).
3. **Multi-seed evaluation** (profile-driven seeds; aggregate across seeds; contract change).
4. **Reference-retrain caching** (new artifact kind; needs SEC-ART review).
5. **Ridge / naive Bayes / kNN templates** (exact decremental updates; new templates, manifest v2).
6. **Drift/regression routing** (base Phase 3 detector; never an implicit forget).
Deferred: Newton-step certified removal (needs ADR relaxing the dense-Hessian ban), model import, chart/wizard UI (new dependencies).

## Consequences
- `contracts/metric-catalog.json` v2 adds `roc_auc` (additive). Macro metrics now use index-based bootstrap, average over classes present in each resample, and macro-F1 is the mean of per-class F1 (previously harmonic mean of macro P/R). Baselines recorded before this change are not comparable; never reinterpret history.
- ROC-AUC is omitted (unavailable, never a pass) when undefined or when n×classes exceeds 2,000,000.
- Verified: worker suite (139 tests), ruff, pyright. Not verified: Go build/tests and DB integration (no Go toolchain in the authoring environment).
