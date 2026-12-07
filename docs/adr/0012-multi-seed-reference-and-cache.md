# ADR-0012: Multi-seed reference evaluation and reference-retrain memoization (roadmap items 4 and 5)

Status: implemented. Worker and control-plane integration are covered by the v7 checks.

## Problem
The reference retrain is a single stochastic training run (one seed). A gap to "the" reference therefore mixes the candidate's
quality with the luck of one initialization, and every attempt in a chain (up to 3) retrains the identical reference again.

## Decision 1 - multi-seed reference (profile field `reference_seeds`, 1..5, default 1)
- Seed k retrains with `parameters.seed + k` (k=0 is the base model's own seed, so `1` is exactly the old behaviour). Bootstrap seeds are
  shared across runs, so differences are attributable to the reference alone.
- Aggregation (`aggregate_reference_runs`): metrics that do not involve the reference are identical and kept. `ref.*` and `gap.*` report the
  **mean of the per-seed points and the envelope of the per-seed intervals** (min of lows, max of highs). This is deliberately conservative:
  seed disagreement widens the interval, so the server's interval-based rule states turn `warning` instead of `pass`; no Go rule change is needed
  and metric names/catalogue are unchanged. It is not a calibrated confidence interval (the envelope over-covers); it is a safety margin.
- Cost: S reference trainings per candidate evaluation (<= 5), bounded by the existing runtime cap.
- Control plane: `LETHE_REFERENCE_SEEDS` (1..5, validated at boot) is frozen into each evaluation job's profile. It is **omitted on the wire when 1**,
  because older workers reject unknown wire fields. Deploy updated workers before enabling a count above one in the control plane.
  New worker + old control plane works (field defaults to 1); new control plane with seeds > 1 requires new workers.

## Decision 2 - reference caching: in-process memoization only
`ReferenceCache` keys on SHA-256 of (template, hyperparameters including seed, exact training bytes). Training is deterministic and models
serialize canonically (ADR-0010), so a hit is the same computation, not a trusted record. Bounded LRU (16 entries, a few MiB), memory only,
never persisted or shared.
**Rejected: a durable server-side cache** (new `reference_model` artifact kind, lookup table, job-scoped read prefixes). Reasons: it makes the
gold-standard reference a trusted stored artifact, so one compromised or buggy evaluation poisons every later attempt (SEC-ART-02: checksum proves
integrity, not authenticity); it needs a migration, plan/complete changes and a SEC-ART review; and at MVP scale (toy models, <= 3 attempts) the saving
is seconds. Revisit only if reference retrains become the measured bottleneck.
Limitation: a hit needs the same worker process to run attempt N+1 (true with the dev profile; partial with several workers).

## Findings made on the way
- `configs/*.yaml` is not loaded by the control plane. The evaluation profile is Go defaults, so spec_upgrade.md's "config-only PR" tuning does not exist yet; the new knob therefore uses an environment variable like the other settings. Decide whether to implement YAML loading or correct the spec.
- The evidence report reads the frozen job profile. It shows `reference_seeds` when the configured count is above one; the omitted single-seed default is interpreted as one.

## Verification
The integration run for this delta verifies worker tests, Ruff, Pyright, Go checks, and a real-stack evidence demo with `LETHE_REFERENCE_SEEDS=3`.
