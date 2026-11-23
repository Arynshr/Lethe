# ADR-0004 — Phase 3 scope, exactness amendment, metrics and evaluation views

Status: **accepted** (human-approved scope; items marked *needs exception* also need `docs/security-exceptions/`).

## 1. Exactness rule amendment (lethe.md §7.5)
- Exactness is **declared and policy-derived, not independently proven**: the server derives `exact` from
  (manifest `exact_unlearning`) AND (platform-constant exact path) AND (plan allowed) AND (executed == planned path)
  AND (exclusion superset verified). "Unaffected shards bit-identical" is worker-attested; stored guarantee wording
  must say "exact per declared path", never "verified exact".
- Policy moves from a single `exactPath` per strategy to a platform-constant path table with a class per path
  (`exact` | `approximate`). Unknown paths stay denied. Any fallback path is `approximate`.
  `required_guarantee=exact` is never met by an approximate path.
- Stub strategies stay `enabled=false`; enabling one requires its path table entry first.

## 2. Drift detector
- Two-sample KS only, implemented with numpy (no scipy, no `river`). ADWIN deferred; add only on a measured need
  and a dependency review (SEC-SUP-02).
- Triggered event -> repair with `requested_by=system`; `system` can never approve.

## 3. Loopback `/metrics` (*needs exception*: SEC-API-13, SEC-SUP-10 scope)
- Separate listener bound to loopback only; refuses non-loopback addresses; absent from the public listener.
- Plain text exposition rendered in-process. No Prometheus/Grafana service, no outbound, no phone-home.
- Labels are enums/counts only (job type, status, backend); never IDs, users, strategy free text, or sample data.

## 4. Evaluation views (pre vs post unlearning) — not external telemetry
- Source: existing `metrics` rows from platform evaluation jobs on the **base** and **candidate** model versions
  (base evaluation job added where missing).
- Aggregates only: forget-set acc, retain-set acc, holdout acc, MIA advantage (labelled weak signal), drift score.
  No per-sample outputs, losses, or IDs, ever (SEC-DATA-10).
- Routes (spec additions, human-approved): `GET /v1/repair-requests/{id}/evaluation`,
  `GET /v1/models/{id}/evaluations`. Role split: viewer/operator see metrics, guarantee and path verbatim;
  admin additionally sees thresholds, advisory flags and per-job runtime data. Thresholds come from config and are
  advisory only; no auto-approval.
- Wording lint applies: "influence removed from version X with guarantee G; source data not purged".

## 5. Order
Stubs + hardware refusal -> exactness table -> KS drift + system repair -> base/candidate evaluation + views ->
loopback metrics -> `demo_phase3.sh`.
