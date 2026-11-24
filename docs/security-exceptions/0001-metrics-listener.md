# Security exception 0001 — loopback metrics listener

- **Rules:** SEC-API-13 (no metrics on the public listener; loopback-only if ever used), SEC-SUP-10 (control-plane
  outbound limited to Postgres and the object store; no telemetry).
- **Status:** **PENDING — requires recorded human approval before merge. The agent cannot grant this (SEC-AGT-05, §16).**
- **Approved by / date:** _______________
- **Expiry (<= 90 days from approval):** _______________
- **Justification:** operators need aggregate job/repair/drift counts without reading the DB.
- **What is added:** an optional second listener (`LETHE_METRICS_ADDR`, default off) serving `GET /metrics` in
  Prometheus text format. Gauges are computed from DB aggregates at scrape time.
- **Risk:** disclosure of aggregate counts to local processes on the host.
- **Compensating controls:** boot refuses any non-loopback address (config + listener, both tested); no outbound
  connections, no new service or dependency; labels are enum-validated (`^[a-z_]{1,32}$`) and families allowlisted, so
  identifiers, users, emails, strategy text and sample data cannot appear (unit-tested); GET only; `no-store`;
  absent from the public listener (demo asserts 404); read-only SQL via the existing `lethe_app` grants.
- **Owner:** _______________
