# Lethe — Build, Run, and Verify

Lethe consists of four local processes:

```text
Browser ──HTTP──> Vite :5173 (development only)
                    │ /v1 proxy
                    v
Browser ──HTTP──> control plane :8080 ──SQL──> PostgreSQL :5432
                         ^
                         │ worker REST API
                    Python worker
```

In an embedded build, the control plane serves the compiled frontend itself on port `8080`; Vite is not needed.
PostgreSQL is the job queue and source of truth. Workers pull jobs, and the control plane never launches them.

Run repository commands from the repository root unless a command explicitly starts with `cd frontend` or
`cd worker-runtime`. Never print `.env`, `.env.worker`, `.data/demo/credentials.env`, or the full process environment.

## 1. Prerequisites

- Go matching the version in `go.mod` (currently Go 1.27.4).
- Python 3.11 or newer and `uv`.
- Node.js with npm.
- Docker Engine with the Compose v2 plugin (`docker compose`, not legacy `docker-compose`).
- `make`, `git`, `curl`, OpenSSL, and a C compiler (`go test -race` requires cgo).
- Linux or WSL2. Under WSL2, keep the checkout on the Linux filesystem, not under `/mnt/c`.

Confirm the main tools:

```bash
go version
uv --version
node --version
npm --version
docker version
docker compose version
```

If `docker compose` is unavailable or the Docker daemon is not reachable, PostgreSQL cannot start and the server,
integration tests, and full smoke tests will fail.

## 2. Install dependencies

The repository lockfiles are authoritative. Do not run `go mod tidy`, `uv lock`, or `npm install` merely to set up a
checkout because those commands can rewrite dependency metadata.

```bash
go mod download
go mod verify

cd worker-runtime
uv sync --frozen
cd ..

cd frontend
npm ci --ignore-scripts
cd ..
```

## 3. Initialize the local application

The PostgreSQL image must be pinned by digest. On a checkout without `.env`, export a verified official image first:

```bash
export POSTGRES_IMAGE='postgres:<major>@sha256:<verified-64-hex-digest>'
make init
```

`make init` performs the supported idempotent initialization sequence:

1. Creates `.env` with mode `0600` if it does not exist.
2. Starts PostgreSQL and reconciles the migrator and application database roles.
3. Applies migrations.
4. Ensures the bootstrap administrator and system identity exist.
5. Builds the embedded frontend.

It reuses existing secrets and persistent database state; it does not rotate credentials. After a reboot, restart only
PostgreSQL with:

```bash
make dev
```

Useful initialization checks:

```bash
make check-config
make test-grants
```

`make dev` starts PostgreSQL only. It does not migrate the schema, start the API, start a worker, or start Vite.

## 4. Run the entire app for development

Use three terminals after `make init`.

### Terminal A — control plane

```bash
make serve
```

The API and embedded frontend listen on `http://127.0.0.1:8080`.

On the first run, prepare the protected demo users, worker token, and browser-demo data while the server is running:

```bash
make demo-setup
```

This command is safe to rerun. It stores local login material under `.data/demo/`; do not print or commit those files.

### Terminal B — worker

```bash
make worker-host
```

The worker loads its protected token, connects outbound to the control plane, and uses `.data/artifacts` in the local
filesystem backend. A worker is required for training, evaluation, repair, and drift jobs, but not for simply browsing
the UI.

### Terminal C — Vite frontend

```bash
cd frontend
npm run dev
```

Open `http://127.0.0.1:5173/`. Vite serves the frontend and proxies `/v1/*` to the control plane on port `8080`, so no
development CORS configuration is required.

Current routes:

- `#/` — public landing page when signed out.
- `#/login` — sign-in page.
- `#/overview` — default signed-in page.
- Deep links such as `#/repairs/<uuid>` show sign-in when necessary and resume after authentication.

Stop the foreground server, worker, and Vite processes with `Ctrl-C`. Stop PostgreSQL while preserving its volume with:

```bash
make down
```

## 5. Run the embedded production-style app

The frontend is embedded into the Go binary at compile time. Rebuild the Go binary after every frontend build:

```bash
make build
make serve
```

Open `http://127.0.0.1:8080/`. Do not run Vite for this mode. Start `make worker-host` in another terminal if workflows
that execute jobs are required.

`make build-ui` rebuilds only `frontend/dist`. `make build` runs `build-ui` first and then `go build ./...`, ensuring the
new frontend output is embedded.

## 6. Health and smoke checks

With the control plane running:

```bash
curl -i http://127.0.0.1:8080/healthz
curl -i http://127.0.0.1:8080/readyz
curl -I http://127.0.0.1:8080/
curl -I http://127.0.0.1:8080/fonts/inter-variable.woff2
curl -I http://127.0.0.1:8080/fonts/jetbrains-mono-variable.woff2
curl -i http://127.0.0.1:8080/v1/unknown
```

Expected results:

- `/readyz` is successful only when PostgreSQL and required application state are ready.
- The UI response retains the locked-down CSP, including `font-src 'self'`.
- Both fonts return `200` and `Content-Type: font/woff2`.
- `/v1/unknown` returns a JSON `404`, never the SPA shell.

Browser smoke checks:

1. `#/` displays the landing page.
2. `#/login` signs in and lands on `#/overview`.
3. A signed-out repair deep link returns to that repair after login.
4. Sign-out returns to the login or landing page.
5. Viewer, operator, and admin accounts see only the appropriate repair and strategy controls.
6. A self-requested repair shows that a different administrator must approve it.

## 7. Frontend commands

Run these from `frontend/`:

| Command | Purpose |
|---|---|
| `npm ci --ignore-scripts` | Reproduce the locked dependency tree without package lifecycle scripts. |
| `npm run dev` | Start Vite on `127.0.0.1:5173` with the `/v1` proxy. |
| `npm run typecheck` | Run strict TypeScript checking without emitting files. |
| `npm run lint` | Run ESLint over frontend sources. |
| `npm test` | Run Vitest component/unit tests once. |
| `npm run test:e2e` | Run the Playwright browser specification; Playwright starts/reuses Vite. |
| `npm run build` | Typecheck and create the production frontend in `dist/`. |
| `npm run fmt` | Rewrite frontend source formatting with Prettier. |

Production artifact checks:

```bash
cd frontend
npm run typecheck
npm run lint
npm test
npm run build

test -d dist/fonts
test -z "$(find dist -type f -name '*.map' -print -quit)"
! grep -q 'style=' dist/index.html
```

The two WOFF2 files and their OFL licences are tracked in `frontend/public/fonts/` and copied to `dist/fonts/` by Vite.

## 8. Repository commands

| Command | Purpose and important behavior |
|---|---|
| `make setup` | Generate/reuse `.env`, start PostgreSQL, and reconcile DB roles. Does not migrate. |
| `make init` | Run setup, migrations, admin initialization, and the frontend build. |
| `make dev` | Start and health-check PostgreSQL only. |
| `make migrate` | Apply migrations through the restricted migrator role. |
| `make bootstrap-admin` | Idempotently ensure the first admin and system identity exist. |
| `make serve` | Start the control plane on `127.0.0.1:8080`. |
| `make worker-host` | Start the local Python worker in the foreground. |
| `make demo-setup` | Prepare protected identities/data for the manual browser demo. |
| `make doctor` | Validate DB/schema/admin/artifacts and the configured worker/plugins. Run after demo setup. |
| `make psql` | Open psql as the restricted `lethe_app` role. |
| `make build-ui` | Build only the Vite frontend. |
| `make build` | Build the frontend, then compile all Go packages with the UI embedded. |
| `make fmt` | Rewrite Go and Python formatting. Review the resulting diff. |
| `make format-check` | Check Go/Python formatting without rewriting files. |
| `make lint` | Run Go vet, static security gates, Ruff, Pyright, and frontend ESLint. |
| `make test` | Run Go race/unit tests, Python tests, and frontend Vitest tests. |
| `make test-int` | Run real-PostgreSQL integration tests. Requires `make dev`. |
| `make test-grants` | Run focused migration and database-grant integration tests. |
| `make fuzz-smoke` | Run the bounded API/store/worker adversarial test subset. |
| `make supply-chain-check` | Validate pins and required lockfiles. |
| `make check` | Run supply-chain, format, lint, unit, integration, and build gates. Requires PostgreSQL. |
| `make demo-evidence` | Run the evidence-first real-server/real-worker API flow. Set `LETHE_REFERENCE_SEEDS=3` to exercise three reference retrains per candidate evaluation. |
| `make demo` | Run the normal real-server/real-worker API flow. |
| `make demo-fault` | Exercise worker death, lease reclaim, checkpoint resume, and zombie rejection. |
| `make demo-phase2` | Exercise evidence, repair, separation-of-duties approval, and promotion. |
| `make demo-phase3` | Exercise the Phase 3 drift/metrics scenario. |
| `make test-e2e` | Run all phase demos: normal, fault, Phase 2, and Phase 3. |
| `make demo-clean` | Clean narrowly scoped state from interrupted demo runs. |
| `make down` | Stop Compose services while preserving the PostgreSQL volume. |
| `make reset` | Destructively remove Compose volumes and `.data/` after confirmation; preserves `.env`. |

For detailed command ownership and side effects, see `docs/make-commands.md`.

`LETHE_REFERENCE_SEEDS` accepts 1–5 and defaults to 1. The control plane freezes it into evaluation jobs; values above 1 require updated workers. The default is omitted from the wire so older workers retain the single-reference behavior.

## 9. Recommended verification workflows

Frontend-only change:

```bash
cd frontend
npm run typecheck
npm run lint
npm test
npm run build
npm run test:e2e
cd ..
make build
```

Backend or database change:

```bash
make dev
make migrate
make test
make test-int
make build
```

Before review:

```bash
make dev
make check
```

For cross-service behavior, additionally run:

```bash
make test-e2e
```

## 10. Troubleshooting

| Symptom | Likely cause | Resolution |
|---|---|---|
| `docker compose` is unknown | Compose v2 plugin is missing | Install Docker Compose v2; the Makefile intentionally uses `docker compose`. |
| Cannot connect to Docker daemon | Docker Desktop/Engine is stopped or WSL integration is disabled | Start the daemon and enable the current WSL distribution. |
| `POSTGRES_IMAGE must be pinned` | A tag-only or placeholder image was supplied | Export an official `tag@sha256:<digest>` reference, then rerun `make init`. |
| Integration tests cannot connect as superuser | PostgreSQL is not running or `.env` does not match its volume | Run `make dev`; if roles are missing, run `make setup`. |
| Password authentication fails after replacing `.env` | The database volume still contains roles using the old secrets | In disposable development only, use `make reset`, then `make init`. |
| Port 5432, 8080, or 5173 is busy | Another database, control plane, or Vite process is running | Inspect listeners with `ss -ltnp`; stop the specific conflicting process. |
| Vite loads but API calls fail | The control plane is not running on port 8080 | Start `make serve` and confirm `/readyz`. |
| Embedded UI is stale | The binary was built before the latest Vite build | Run `make build`, then restart `make serve`. |
| Jobs remain queued | No eligible worker is running | Start `make worker-host` and verify its protected configuration with `make doctor`. |
| `429 admission_rejected` | Another queued/running job occupies the dev limit | Diagnose the existing job; use `make demo-clean` only for abandoned demo state. |
| `go test -race` requires cgo/GCC | A C compiler is missing | Install the platform build-essential/compiler package. |
| `npm run test:e2e` cannot launch a browser | Playwright browser binaries are absent | Install the required Playwright browser for the development machine, then rerun the test. |

`make reset` deletes persistent development database volumes and `.data/`. Use it only when that data is intentionally
disposable; it is not a general cache-cleaning command.
