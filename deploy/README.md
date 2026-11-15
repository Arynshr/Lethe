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
