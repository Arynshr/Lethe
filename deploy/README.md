# Deploy notes (skeleton, Task 1.6)
- **Secret rotation:** JWT key (invalidates sessions), DB passwords (`ALTER ROLE`, then `.env`), worker tokens (rotate = immediate), bootstrap password (one-time). Object-store creds: when the s3 profile exists.
- **DB roles/grants:** `lethe_migrator` = DDL only via `make migrate`; `lethe_app` = DML only; `audit_logs` has UPDATE/DELETE/TRUNCATE revoked. Proven by `make test-grants`.
- **Bucket lifecycle:** `repairs/` and `checkpoints/` need expiry rules (orphaned id_list artifacts stay sensitive).
- **Credential scopes:** SEC-ART-06.
- **Egress gaps:** none enforced locally; document per host.
- **Backup gap:** forgotten data persists in backups and object versioning.


## Tranche 2 additions
- **Secrets:** `MIGRATOR_DATABASE_URL` (migrator role, used only by `server migrate`) and `LETHE_BOOTSTRAP_ADMIN_PASSWORD` (first admin; rotate by creating a new admin and disabling the old one) join the closed inventory. `JWT_SIGNING_KEY` rotation invalidates all sessions; worker tokens are revoked immediately via `POST /v1/workers/{id}/revoke`.
- **Login throttling and rate limiters are in-process** (single replica only).
- **golang-migrate** takes a session advisory lock: run `migrate` over a direct connection, not a transaction-mode pooler.
- **Fiber `ReadTimeout` is 120 s** (uploads); put a reverse proxy with header-read timeouts in front when hosted.

## Phase 2 notes
- **Grants (0003):** `lethe_app` has SELECT/INSERT on `repair_requests` and `drift_events`, column-limited UPDATE on `repair_requests`, no DELETE/TRUNCATE (proven by `TestRepair_AppRoleCannotDeleteOrTruncate`).
- **Bucket lifecycle:** add expiry rules for `repairs/` (id_list artifacts hold sample IDs and stay sensitive) and `checkpoints/`. Orphaned `datasets/<id>/<candidate>/` links of failed repairs are harmless but should be pruned.
- **Credential scopes:** workers write only `models/` and `checkpoints/`; the exclusion list of a candidate therefore lives under `models/`. The API writes `datasets/`, `repairs/`.
- **Backup gap (unchanged, documented):** forgetting is logical. Source data, backups and object versions are not purged.
- **Strategy upgrade:** a new worker image registers `sisa` 1.1.0 disabled; an admin enables it. Models trained by 1.0.0 cannot be unlearned; retrain with 1.1.0 and promote.


## Phase 3 additions
- **Env (non-secret):** `LETHE_DRIFT_ALPHA` (default `0.01`, 1e-6..0.1); `LETHE_METRICS_ADDR` (loopback `host:port`,
  default empty = disabled; needs `docs/security-exceptions/0001-metrics-listener.md` approved before enabling in any
  shared environment).
- **Credential scopes (SEC-ART-06):** workers now also need *read* on `drift/` (drift batch input); the API still only
  writes `drift/`. Add a lifecycle rule on `drift/` like `repairs/` and `checkpoints/`: uploaded batches are sensitive and
  orphans (job never completed) must expire.
- **Hardware:** strategies with `min_hardware: gpu` (`full_retrain`) show as "External hardware required" in the UI and
  are refused with `422` on a CPU-only pool.
