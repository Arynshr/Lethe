# ADR-0015: Drift and regression routing

Status: accepted by engineering delegation; human confirmation required (new read route, migration 0009, drift spec v2).

## Context
A KS drift pipeline and a system-requested rollback already existed. What was missing: the rollback was proposed with no
evidence that the older model is better on the drifted data. Under covariate shift an older model of the same lineage is
usually no better, so "drift => rollback" is a weak default. Nothing was recorded when drift was seen but no rollback was
possible, and the invariant "drift never creates a forget" had no test.

## Decision
- Keep the KS detector (per-feature KS, Bonferroni; sound for batch uploads). ADWIN is NOT added: it is a streaming
  change detector and this API receives batches.
- `drift_check.v2`: if the uploaded batch also has integer labels `y`, the worker scores the current model and the safe
  rollback target on the same rows and reports aggregates plus a paired bootstrap interval of (target - current) accuracy.
- The server derives the decision (`policy.DecideDrift`, pure, fail-to-review): `rollback` only if the interval lies above
  zero (labelled), or KS triggered on an unlabelled batch with a safe target (the base-spec behaviour, recorded as basis
  `covariate_only`); `review` when something changed but rollback is unsupported/stale/unsafe/unhelpful (no repair);
  `none` otherwise. A stale or different target, a moved base or an open repair never yields a duplicate or a stale proposal.
- Every event stores recommendation, basis, regression flag and aggregate accuracies (migration 0009, nullable columns).
  `GET /v1/drift-events` (viewer) lists them; the model page has a Drift panel.
- Invariant: the only repair constructor reachable from drift is a `drift` rollback requested by the system user. Proven by
  an exhaustive policy test, a DB-level integration test (including accuracy collapse scenarios), and the demo.

## Consequences / limits
- A v1-only worker fails v2 drift jobs as `unsupported` (non-retryable): deploy workers before the control plane.
- Absolute regression vs the baseline accuracy is not computed; the paired comparison is the actionable signal. Add later
  if needed.
- Needs labels to say anything about model quality. Unlabelled drift stays advisory-grade and is labelled as such.
