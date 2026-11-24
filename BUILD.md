# Lethe — Phase 0: Build, Run, Test (WSL2 + uv)

Control plane (Go + Fiber v2) · Postgres · Python worker (uv) · curl-driven. No frontend in Phase 0.
Rules of the road: `instructions.md`, `security.md`. Never `cat .env`, `env`, `printenv`, or `docker compose config` — they print secrets.

---

## 0. Mental model (read once)

```
curl / scripts ──HTTP :8080──> control-plane (Go) ──SQL──> Postgres (docker, 127.0.0.1:5432)
                                      ▲
worker (Python, uv) ──outbound HTTP, Bearer lw_… token──┘      shared artifact dir: .data/artifacts
```
- The `jobs` table is the queue. The worker **pulls** (`/v1/worker/claim`); the server never launches it.
- Two DB roles: `lethe_migrator` (DDL, used only by `migrate`) and `lethe_app` (DML, used by the server).
- Server and worker share a **filesystem artifact directory** in dev. Both must resolve to the same path.
- `make dev` only starts Postgres. The server and worker are started by you (§6) or by `make demo`.

---

## 1. WSL2 prerequisites

**Do this first — it prevents ~80% of problems.**

1. WSL2 with Ubuntu 22.04/24.04: in PowerShell `wsl --install -d Ubuntu`, then `wsl --status` must show *Default Version: 2*.
2. **Keep the repo on the Linux filesystem** (`~/lethe`), never under `/mnt/c/...`. `/mnt/c` is slow, breaks file modes (`0600`/`0700` checks), and causes CRLF and watcher problems.
3. Docker: either
   - Docker Desktop → Settings → Resources → WSL Integration → enable your Ubuntu distro; or
   - native Docker Engine inside WSL (`docker.io` + `docker-compose-v2`, `sudo usermod -aG docker $USER`, then restart the WSL shell).
   Check: `docker version` and `docker compose version` (must be Compose **v2**, i.e. `docker compose`, not `docker-compose`).
4. System packages:
   ```
   sudo apt update && sudo apt install -y build-essential make curl openssl unzip git python3
   ```
   `build-essential` (gcc) is **required**: `go test -race` needs cgo.
5. Go (latest stable). Don't use `apt install golang` (too old). Install from https://go.dev/dl/ :
   ```
   sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf go1.XX.X.linux-amd64.tar.gz
   echo 'export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin' >> ~/.bashrc && source ~/.bashrc
   go version
   ```
6. uv: `curl -LsSf https://astral.sh/uv/install.sh | sh` then reopen the shell; `uv --version`.
7. Line endings (if the repo came from Windows/zip): `sudo apt install -y dos2unix && find . -name '*.sh' -exec dos2unix {} +` and `git config --global core.autocrlf input`.

---

## 2. Get the code

```
cd ~ && unzip lethe-phase0-complete.zip && cd src     # or: git clone … && cd lethe
chmod +x scripts/*.sh
ls Makefile go.mod control-plane worker-runtime          # sanity check you're at the repo root
```
All commands below run from the repo root.

---

## 3. One-time online bootstrap

```
go mod tidy                      # writes go.sum. Review the resolved versions in git diff.
go mod verify
(cd worker-runtime && uv lock && uv sync --frozen)   # hashed lockfile + venv (.venv), includes dev tools
```
- `go.mod` pins a `go` version. If your Go is older, Go auto-downloads the toolchain (needs network). If that version does not exist, edit the `go` line to your installed version and re-run `go mod tidy`.
- Python ≥ 3.11 is required; uv will fetch one if needed (`uv python install 3.12`).

### Pin Postgres by digest (mandatory)
`make setup` refuses unpinned images.
```
docker pull postgres:17                                   # use the current stable major
docker buildx imagetools inspect postgres:17 | head -5     # shows the manifest-list digest
export POSTGRES_IMAGE='postgres:17@sha256:<64-hex-digest>'
```
Compare the digest against Docker Hub's official `postgres` page. Add the export to `~/.bashrc` if you want it persistent (it is not a secret).

---

## 4. Initialize the local application

```
make init       # setup/reconcile DB roles, migrate, ensure admin, build embedded UI
make doctor     # safe readiness check; after make demo-setup it also validates the worker token/plugins
make test-grants   # proves lethe_app cannot UPDATE/DELETE/TRUNCATE audit_logs or run DDL
make check-config  # validates config; prints non-secret settings only
```
- `make setup` creates `.env` once and safely reuses it to repair roles if the PostgreSQL volume was replaced.
- `make reset` confirms, drops volumes and `.data/`, and preserves `.env`; follow it with `make init`.
- After a reboot / `wsl --shutdown`: `make dev` (restarts Postgres; data persists in the `pgdata` volume).
- Port 5432 is bound to `127.0.0.1` only.

---

## 5. Build, lint, test

| Command | What it does | Needs |
|---|---|---|
| `make build` | `go build ./...` | Go |
| `make fmt` | gofmt + ruff format | uv |
| `make lint` | `go vet`, static gates (forbidden APIs, raw `SET status`, `SELECT *`, wording), ruff (`S` rules), pyright strict | uv, network on first pyright run |
| `make test` | Go unit tests with `-race` + Python pytest | gcc |
| `make test-int` | Integration tests (real Postgres, tag `integration`): grants, migrations up/down/up, claim race, fencing, HEAD race, API flows, canary secret | `.env`, Postgres running |
| `make test-grants` | Grants + migration tests only | same |
| `make fuzz-smoke` | Adversarial/abuse subset | — |
| `make check` | supply-chain pins, format check, lint, unit + integration tests, build | all |
| `make demo` / `make test-e2e` | Phase 0 demo / all phase exit demos (§7) | all + `curl`, `python3` |

Targeted runs:
```
go test -race -count=1 -run TestFence ./control-plane/internal/store     # unit scope
scripts/test_int.sh -run 'TestClaimRace|TestFence'                       # integration scope
(cd worker-runtime && uv run pytest -x -q tests/test_checkpoint.py)
```
Integration tests create throwaway databases using the Postgres superuser URL derived inside `scripts/test_int.sh`; nothing is printed.

---

## 6. Run the system manually

Use three terminals, all at the repo root. First run `make init`, then:

**Terminal A — server**

```bash
make serve
```

In another terminal prepare the protected demo identities/assets once (safe to rerun):

```bash
make demo-setup
```

**Terminal B — worker**

```bash
make worker-host
```

Open `http://127.0.0.1:8080`; protected demo login values are in `.data/demo/credentials.env`.

The historical Phase 0 walkthrough below predates Parquet validation and is not a supported startup path for the
evidence-first application. Use the Make targets above; the old section remains only as protocol history.

**Terminal A — server**
```
set -a; . ./.env; set +a
go run ./control-plane/cmd/server bootstrap-admin    # once; exit code 3 = an admin already exists (fine)
go run ./control-plane/cmd/server serve              # listens on 127.0.0.1:8080
```
(`make bootstrap-admin` does the first command.) Check: `curl -s localhost:8080/readyz` → `{"status":"ready"}`.

**Terminal B — API calls** (this is the same flow as `scripts/demo.sh`)
```
set -a; . ./.env; set +a; API=http://127.0.0.1:8080
j() { python3 -c "import sys,json; print(json.load(sys.stdin)['$1'])"; }

# 1. Admin login
ADMIN=$(curl -s $API/v1/auth/login -H 'Content-Type: application/json' \
  -d "{\"email\":\"$LETHE_BOOTSTRAP_ADMIN_EMAIL\",\"password\":\"$LETHE_BOOTSTRAP_ADMIN_PASSWORD\"}" | j token)

# 2. Operator user (password 12–128 chars)
curl -s $API/v1/users -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d '{"email":"op@lethe.local","password":"change-me-long-enough-1","role":"operator"}'
OP=$(curl -s $API/v1/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"op@lethe.local","password":"change-me-long-enough-1"}' | j token)

# 3. Worker (token shown ONCE) → .env.worker with 0600
umask 077
R=$(curl -s $API/v1/workers -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d '{"name":"local-1","backend_type":"local"}')
echo "LETHE_WORKER_TOKEN=$(echo "$R" | j token)" > .env.worker; WID=$(echo "$R" | j id)
```
**Terminal C — worker**
```
make worker-host     # loads .env.worker, http://127.0.0.1:8080, LETHE_INSECURE_LOCAL=1, artifacts in .data/artifacts
```
Back in B — synthetic data, project → dataset → upload → model → train:
```
uv run --project worker-runtime python - /tmp/data.safetensors <<'PY'
import sys, numpy as np
from safetensors.numpy import save_file
r = np.random.default_rng(7)
x = np.vstack([r.normal(-2,1,(100,4)), r.normal(2,1,(100,4))]).astype(np.float32)
save_file({"X": x, "y": np.array([0]*100+[1]*100, dtype=np.int64)}, sys.argv[1])
PY
H=(-H "Authorization: Bearer $OP")
PROJ=$(curl -s $API/v1/projects "${H[@]}" -H 'Content-Type: application/json' -d '{"name":"demo"}' | j id)
DS=$(curl -s $API/v1/datasets "${H[@]}" -H 'Content-Type: application/json' -d "{\"project_id\":\"$PROJ\",\"name\":\"toy\"}" | j id)
DSV=$(curl -s $API/v1/datasets/$DS/versions "${H[@]}" -H 'Content-Type: application/octet-stream' --data-binary @/tmp/data.safetensors | j id)
sha256sum /tmp/data.safetensors        # must equal the "checksum" returned for the version
MODEL=$(curl -s $API/v1/models "${H[@]}" -H 'Content-Type: application/json' -d "{\"project_id\":\"$PROJ\",\"name\":\"clf\"}" | j id)
JOB=$(curl -s $API/v1/experiments "${H[@]}" -H 'Content-Type: application/json' \
  -d "{\"project_id\":\"$PROJ\",\"model_id\":\"$MODEL\",\"dataset_version_id\":\"$DSV\"}" | j job_id)
watch -n1 "curl -s $API/v1/jobs/$JOB -H 'Authorization: Bearer $OP'"     # queued → running → succeeded
curl -s $API/v1/models/$MODEL/versions "${H[@]}"                           # one 'ready' version + sha256 checksum
curl -s "$API/v1/audit-logs?limit=50" "${H[@]}"
```
Other operations: `POST /v1/jobs/{id}/cancel` (operator), `POST /v1/workers/{id}/rotate` and `/revoke` (admin; body `{}`).
Expected rejections to try: no token → 401; operator on `/v1/users` → 403; user JWT on `/v1/worker/claim` → 401; worker token on `/v1/projects` → 401; second experiment while one is active (limit 1) → 429; revoked/rotated worker token → 401 immediately.

---

## 7. Phase 0 exit demo

```
make demo
```
Starts its own server (port `18080`, temp artifact dir), runs migrations, bootstraps admin, creates users/worker, uploads synthetic data, trains with a **real worker process**, and asserts: states `queued→running→succeeded`, checksum match, `train_accuracy > 0.9`, no storage URIs/job payloads in any response, 429 at the admission limit, token rejections, rotation, revocation, complete audit trail, no secrets in logs. Success ends with `PHASE 0 DEMO PASSED`; any failure prints `DEMO FAIL: …`.
Stop the manual server (Terminal A) is **not** required — the demo uses a different port — but DB state is shared, so a manual worker named `demo-worker` collision is the only thing to avoid.

---

## 8. Configuration reference

| Variable | Required | Notes |
|---|---|---|
| `DATABASE_URL` | yes | `lethe_app` DSN (server) |
| `MIGRATOR_DATABASE_URL` | for `migrate` | `lethe_migrator` DSN |
| `JWT_SIGNING_KEY` | yes | ≥32 bytes, non-placeholder; weak ⇒ refuses boot |
| `LETHE_JWT_AUDIENCE` | yes | e.g. `lethe-dev` |
| `LETHE_BOOTSTRAP_ADMIN_EMAIL/PASSWORD` | for `bootstrap-admin` | refused if an admin exists |
| `LETHE_LISTEN_ADDR` | no | default `127.0.0.1:8080` |
| `LETHE_ADMISSION_LIMIT` | no | queued+running per backend (dev = 1) |
| `LETHE_ARTIFACT_DIR` | no | default `.data/artifacts` (relative!) |
| `LETHE_MAX_UPLOAD_BYTES`, `LETHE_JWT_MAX_LIFETIME`, `LETHE_JWT_ISSUER` | no | limits/claims |
| Worker: `LETHE_WORKER_TOKEN`, `LETHE_API_URL`, `LETHE_INSECURE_LOCAL=1`, `LETHE_WORKDIR`, `LETHE_ARTIFACT_DIR` | token+URL | http only on loopback with the flag |

Secrets live only in `.env` / `.env.worker` (both `0600`, gitignored). Rotating: JWT key (invalidates sessions) → edit `.env`, restart server; worker token → `/rotate`; DB passwords → see `deploy/README.md`.

---

## 9. Troubleshooting (probable errors)

| Symptom | Cause | Fix |
|---|---|---|
| `make: command not found` / `go: command not found` | tools missing / PATH not reloaded | §1; `source ~/.bashrc` |
| `$'\r': command not found`, `bad interpreter` | CRLF line endings | `dos2unix scripts/*.sh`; keep repo in `~/` |
| `Permission denied` on scripts | exec bit lost | `chmod +x scripts/*.sh` |
| `POSTGRES_IMAGE must be pinned by sha256 digest` | tag-only image | §3 digest step |
| `docker: command not found` / `Cannot connect to the Docker daemon` | WSL integration off / daemon stopped | enable Docker Desktop WSL integration, or `sudo service docker start` |
| `docker compose` unknown command | Compose v1 or plugin missing | install `docker-compose-v2` / update Docker Desktop |
| `variable is not set` / `required` from compose | `.env` missing or run outside repo root | `make setup`; run from root |
| `.env exists; refusing to overwrite` | by design | `make reset` or delete `.env` **and** the volume together (passwords must match the DB volume) |
| `port is already allocated` :5432 | Windows Postgres or another container | stop it, or `ss -ltnp \| grep 5432`; WSL forwards localhost to Windows |
| `password authentication failed for user "lethe_app"` | `.env` regenerated but `pgdata` volume kept old roles | `make reset && make setup` |
| `permission denied for schema public` on migrate | roles not created (setup interrupted) | `make reset && make setup` |
| `migrate.failed` with dirty state | a failed partial migration | `make reset` in dev (never edit applied migrations) |
| `boot.refused invalid_config` | weak/missing secret, bad audience, load not exported | `set -a; . ./.env; set +a`; `make check-config` (reports variable *names*, not values) |
| `go test -race`: `requires cgo` / `gcc not found` | no compiler | `sudo apt install build-essential` |
| `go: updates to go.mod needed` / missing `go.sum` entry | `go mod tidy` not run | `go mod tidy` (online) |
| `toolchain not available` | `go` directive newer than any release | set the `go` line to your installed version |
| `uv sync --frozen` fails: lockfile out of date | pyproject changed or no lock | `uv lock` then `uv sync --frozen` |
| pyright can't start / tries to download Node | first run offline | run once online; or `uv run pyright` after `uv sync` |
| `make test-int`: connection refused | Postgres down | `make dev` |
| Integration test fails on `lethe_app` grants | migrations not applied or run as wrong role | `make migrate` |
| Login → `429` | throttle backoff or 20/min per-IP limit | wait a minute; backoff decays; don't hammer |
| Login → `401 invalid_credentials` after changing `.env` | admin was created with the old password | bootstrap only runs if no admin exists; `make reset` in dev |
| `bootstrap-admin` exit 3 | admin already exists | expected |
| User create → `400` | password outside 12–128 or bad role | fix input |
| `401` on `/v1/projects` with a worker token (and reverse) | chains are separate by design (SEC-AUTH-07) | use the right credential |
| `400` on JSON calls | unknown field, trailing data, wrong `Content-Type`, oversize | send exactly the documented fields with `application/json` |
| Upload → `413` / `400` | over `LETHE_MAX_UPLOAD_BYTES` or not `application/octet-stream` | raise limit / fix header |
| Job stays `queued` | no worker, wrong `backend_type`, worker token revoked/rotated | start `make worker-host`; worker `backend_type` must be `local` |
| Job stays `running` after you killed the worker | stale sweep is Phase 1; worker also holds its claim | cancel via `/v1/jobs/{id}/cancel`, create a new worker; (retry/resume lands in Phase 1) |
| Experiment → `429` | admission limit 1 reached | wait for the job or cancel it |
| Worker: `https required` | URL not https | `LETHE_INSECURE_LOCAL=1` with a loopback URL only |
| Worker 401 right after start | token not exported / `.env.worker` stale | recreate worker or `/rotate`, rewrite `.env.worker` |
| Worker `artifact_corrupt` / file not found | server and worker artifact dirs differ | run both from the repo root (relative `.data/artifacts`) or set the same absolute `LETHE_ARTIFACT_DIR` |
| `permission` errors in `.data/` | created as another user/`sudo` | `rm -rf .data` and re-run as your user |
| Demo: `address already in use` | `LETHE_DEMO_PORT` (18080) busy | `LETHE_DEMO_PORT=18081 make demo` |
| Demo hangs at readiness | server failed to boot | read `server.log` path printed on fail; usually config or DB down |
| Slow builds/tests, flaky file modes | repo under `/mnt/c` | move to `~/` |
| WSL clock drift → JWT "not yet valid"/expired | WSL time skew after sleep | `sudo hwclock -s` or `wsl --shutdown` and restart |
| Out of memory in WSL | default WSL limit | `%UserProfile%\.wslconfig` → `[wsl2] memory=4GB`, then `wsl --shutdown` |

---

## 10. Clean up

```
make down        # stop Postgres, keep data
make reset       # stop and drop DB volume + .data/ (asks first)
rm -f .env.worker
```

## 11. Known Phase 0 limits (by design)
No stale-job sweep / retry-resume / max-runtime kill (Phase 1); no repair, forget, approval or model promotion (Phase 2); no frontend; HTTP on loopback only (`--insecure-local`); `.env` handling is yours — never commit it.
