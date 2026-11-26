# Make Commands Guide

This guide is the developer-facing contract for the repository's `make` targets. Run targets from the repository root. Prefer these targets over ad hoc equivalents because they preserve the project's test flags, database roles, and security gates.

## Quick chooser

| Goal | Command |
|---|---|
| Initialize or reconcile a checkout | `make init` |
| Start or resume the local PostgreSQL service | `make dev` |
| Apply schema migrations | `make migrate` |
| Validate configuration without starting the server | `make check-config` |
| Validate database, schema, admin, artifacts, worker token, and plugins | `make doctor` |
| Start the control plane | `make serve` |
| Run fast unit and contract tests | `make test` |
| Run static analysis and strict type checks | `make lint` |
| Run database integration tests | `make test-int` |
| Run the standard pre-PR gate | `make check` |
| Exercise the normal real-worker flow | `make demo` |
| Exercise all phase demos | `make test-e2e` |
| Connect to the dev database as the restricted app role | `make psql` |
| Stop local services while preserving data | `make down` |
| Delete local database volumes and artifact data | `make reset` |

## Scope model

The commands act on four different scopes. Check the scope before running a command:

| Scope | Contents | Owner responsibility |
|---|---|---|
| Source tree | Go and Python source, contracts, tests | Developers keep formatting, lint, tests, and build green. |
| Local runtime | PostgreSQL container, control-plane process, worker process | Developers start only what the task needs and stop foreground processes cleanly. |
| Persistent dev state | PostgreSQL volume, users, jobs, strategies, audit rows | Database and demo commands may retain state between runs; do not treat it as a cache. |
| Local artifacts and secrets | `.data/`, `.env`, `.env.worker`, temporary demo directories | Never print or commit secrets. Treat reset and token rotation as operational actions. |

## Environment and lifecycle commands

### `make setup`

Use directly when only PostgreSQL and its roles need reconciliation. Most developers should use `make init`.

- Requires Docker, Compose, and OpenSSL. A new `.env` additionally requires `POSTGRES_IMAGE` set to a verified digest-pinned PostgreSQL image.
- Generates `.env` with mode `0600` without printing secrets when it is absent.
- Reuses an existing mode-`0600` `.env` and idempotently recreates/reconciles database roles when a volume was replaced.
- Starts PostgreSQL and creates the restricted `lethe_app` and `lethe_migrator` roles.
- Scope: secrets, Compose runtime, persistent database roles.
- Responsibility: environment owner or developer onboarding the checkout.

It does not apply application migrations or create the first admin.

### `make init`

The idempotent application initialization path: reconciles PostgreSQL and roles, applies migrations, ensures the
bootstrap admin/system identity exists, and builds the embedded SPA. Running it again is safe and does not rotate
credentials.

### `make serve`

Starts the control plane after fail-closed checks for database connectivity, current schema, an initialized admin,
the artifact backend, route completeness, and successful socket binding. It never announces `server.listening`
before the socket has actually been acquired.

### `make doctor`

Performs non-secret readiness checks without starting long-running processes. It validates the database/schema/admin
and artifact backend, then validates the protected demo worker token shape and discovers all installed strategies.

### `make dev`

Starts and health-checks the Compose PostgreSQL service. It does not start the control plane or a worker, and it does not migrate the schema.

- Scope: local runtime only; the existing database volume is reused.
- Responsibility: any developer running integration tests, migrations, or demos.

### `make down`

Stops and removes the Compose container and network while preserving the PostgreSQL volume.

- Scope: local runtime.
- Responsibility: the developer who started the local stack.
- Safe when data must survive the stop.

### `make reset`

Prompts for confirmation, then removes Compose volumes and `.data/`.

- Scope: persistent dev database and local artifacts.
- Responsibility: environment owner who has confirmed the data is disposable.
- Destructive: database contents and local artifacts cannot be recovered through the project.
- Preserves `.env`; it does not rotate or regenerate secrets.

Use reset for an intentionally clean database, not as a general test or admission-queue fix.

## Database and identity commands

### `make migrate`

Applies all pending migrations through the `lethe_migrator` connection.

- Requires `.env` and a reachable PostgreSQL service.
- Scope: database schema and grants.
- Responsibility: schema owners after migration review; all developers before running code against a newer schema.
- It never starts PostgreSQL automatically.

### `make bootstrap-admin`

Creates the first admin and system identity using bootstrap values from `.env`.

- Requires a migrated database.
- Scope: persistent identities and an audit row.
- Responsibility: environment owner during initial initialization.
- Idempotent through Make: an existing admin is reported as already initialized and succeeds. The low-level
  `bootstrap-admin` CLI command retains its one-shot conflict behavior for automation that needs it.

### `make psql`

Opens `psql` inside the PostgreSQL container as `lethe_app`.

- Scope: persistent dev data with application-role permissions.
- Responsibility: developers performing read-first diagnosis.
- The restricted role cannot perform migrations or mutate protected audit history.
- Do not paste secrets, tokens, sample IDs, or raw dataset rows into terminals or issue reports.

### `make test-grants`

Runs the focused migration and database-grant integration tests.

- Requires PostgreSQL from `make dev` and valid test credentials in `.env`.
- Scope: disposable integration-test databases created by the harness.
- Responsibility: schema, security, and persistence changes.

### `make check-config`

Loads the application configuration and reports only its safe projection.

- Scope: configuration validation; no server is started.
- Responsibility: developers changing `.env` inputs or configuration code.
- It must never be replaced with commands that dump the environment.

## Source-quality commands

### `make fmt`

Formats Go code and Python code.

- Scope: source tree.
- Responsibility: every code author before review.
- Mutating: it rewrites files in place. Review the resulting diff.

### `make lint`

Runs Go vet, project static/security gates, Ruff, and strict Pyright checks.

- Scope: source and contracts; dependency tools may update local caches.
- Responsibility: every code author; security-sensitive changes must inspect static-gate failures rather than suppress them.
- Does not format files or run tests.

### `make format-check`

Checks Go and Python formatting without rewriting the source tree. This is the formatting gate used by `make check` and CI; use `make fmt` explicitly when you want to apply formatting changes.

### `make supply-chain-check`

Rejects placeholder, floating, or non-SHA GitHub Action references and verifies that the required Go and Python lockfiles are present in their expected format.

### `make test`

Runs Go tests with the race detector and no result cache, followed by the Python test suite.

- Scope: unit, contract, and non-tagged tests across Go and Python.
- Responsibility: every code author during implementation.
- Does not start PostgreSQL and does not include tagged database integration tests.

### `make test-int`

Runs integration-tagged Go tests against real PostgreSQL.

- Requires `make dev`; the target does not start PostgreSQL.
- Scope: isolated test databases managed by the integration harness.
- Responsibility: API, store, scheduler, migration, authorization, and security changes.

### `make fuzz-smoke`

Runs the bounded adversarial/abuse smoke set for store, worker API, and HTTP API packages.

- Scope: targeted security and abuse tests.
- Responsibility: developers changing parsers, validation, storage keys, worker payloads, or API boundaries.
- This is a smoke target, not the long-running nightly fuzz suite.

### `make build`

Compiles all Go packages.

- Scope: build compatibility only.
- Responsibility: every code author, especially after package or command wiring changes.
- Does not build a release image or the Python worker environment.

### `make check`

Runs the standard local gate: `supply-chain-check`, `format-check`, `lint`, `test`, `test-int`, and `build`.

- Requires PostgreSQL from `make dev` because it includes `test-int`.
- Scope: source formatting, static checks, unit/contract tests, integration tests, and Go build.
- Responsibility: the change owner before handing work to review.
- Non-mutating: formatting differences fail instead of being rewritten.
- It does not run `fuzz-smoke` or end-to-end demos.

## Runtime and demo commands

### `make worker-host`

Runs the Python worker as a foreground host process for fast local iteration.

- Requires `.env.worker`, a reachable control plane, and the worker Python environment.
- Defaults to `http://127.0.0.1:8080` and `.data/artifacts`.
- Scope: long-running worker process and local artifacts.
- Responsibility: worker-runtime and plugin developers. Stop it cleanly when finished.

### `make demo-clean`

Releases state left by interrupted local demos.

- Requires running Compose PostgreSQL and the migrated dev schema.
- Stops process groups recorded by prior demo runs and removes their scoped temporary artifact directories.
- Revokes credentials for prior generated `demo-worker-*` and `fault-{a,b}-*` workers so an untracked legacy process cannot claim a new job.
- Cancels only active local training jobs created by generated demo operators for projects named `demo` or `fault`.
- Takes the admission lock and records cancellation audit rows.
- Disables only the SISA version declared by the current plugin manifest so the demo can prove disabled-by-default registration again.
- Preserves terminal jobs, unrelated jobs, strategy definitions, and audit history.
- Scope: tracked demo processes, scoped `.data/demo-runtime/` artifacts, and narrowly selected persistent demo state; it is not a dependency-cache cleaner.
- Responsibility: demo maintainers and developers recovering an interrupted demo.

`make demo`, `make demo-fault`, and `make demo-phase2` invoke this cleanup automatically.

### `make demo`

Runs the normal public-API flow with a real control-plane process and worker: project, dataset, training, admission rejection, SISA training, token rotation, revocation, and audit verification.

- Requires `make dev`, `.env`, Go, `uv`, Curl, OpenSSL, and the worker dependencies.
- Runs `demo-clean` first, then applies migrations and bootstraps an admin if needed.
- Uses temporary artifacts and processes, but writes users, jobs, models, strategies, and audit entries to the persistent dev database.
- Scope: full local runtime and persistent demo state.
- Responsibility: feature owners validating the phase exit path.

The intentional second submission returns `429` because the dev admission limit is one. A `429` on the first submission means a queued or running job already consumes admission capacity; use `make demo-clean` rather than deleting caches.

### `make demo-fault`

Runs the Phase 1 recovery scenario: kill one worker, reclaim its stale lease, resume from a checkpoint on another worker, and reject zombie calls.

- Requires the same runtime dependencies as `make demo`.
- Runs the scoped demo cleanup before starting.
- Temporarily shortens stale/sweep intervals for the demo process.
- Scope: full local runtime, process termination, and persistent dev database state.
- Responsibility: scheduler, fencing, checkpoint, and worker-recovery changes.

### `make demo-phase2`

Runs the Phase 2 public-API exit path: ID-bearing SISA training, promotion by a separate principal, exact forget, platform evaluation, self-approval rejection, approval by a different admin, and atomic candidate promotion.

- Requires the same runtime dependencies as `make demo` and a current Phase 2 schema.
- Runs the scoped demo cleanup before starting.
- Scope: full local runtime and persistent model/job state.
- Responsibility: Phase 2 owners and maintainers changing repair policy, evaluation, approval, or promotion.

### `make test-e2e`

Runs `demo`, `demo-fault`, and `demo-phase2`.

- Scope: all local end-to-end scenarios and their persistent dev records.
- Responsibility: phase owners before an exit review and maintainers changing cross-service behavior.
- This is slower and more stateful than `make check`; it is not part of `make check`.

## Recommended workflows

Fresh checkout:

```bash
export POSTGRES_IMAGE='postgres:<version>@sha256:<verified-digest>'
make setup
make demo
```

Daily code iteration without database changes:

```bash
make test
make lint
```

Database or API work:

```bash
make dev
make migrate
make test-int
make check
```

Before review:

```bash
make dev
make check
```

For a cross-service or phase-exit change, additionally run:

```bash
make test-e2e
```

Stop services while retaining state:

```bash
make down
```

## Common command-selection mistakes

- `429 admission_rejected` is database queue state, not a Go, Python, or Docker cache problem. Use `make demo-clean` only for abandoned demo jobs; diagnose non-demo jobs before cancelling them.
- `make check` does not start PostgreSQL. Run `make dev` first when integration tests report connection failures.
- `make dev` does not migrate or start the API. Use `make migrate`, then run the desired server or demo command.
- `make down` preserves the database; `make reset` deletes it.
- `make fmt` changes files; `make format-check` and `make check` do not.
- `make test` is not the integration suite, and `make check` is not the end-to-end suite.
- A `uv` cache permission error is a local tool-cache issue; it is unrelated to admission state and should not be fixed by deleting database records.
