# Lethe

Lethe is a distributed model repair and machine-unlearning platform. It gives ML teams one workflow to train versioned models, remove selected training-sample influence, roll back unsafe versions, respond to drift, evaluate repair evidence, and promote an approved result.

Lethe removes influence from a model version; it does not purge source data, backups, or object-store history.

**Status:** the evidence-first MVP and local CPU workflow are implemented. Lethe is under active development; hosted storage, deployment automation, and production hardening are not complete.

## Product overview

Lethe separates orchestration from ML execution:

- The **control plane** owns identity, policy, lineage, scheduling, approvals, audit records, and the web/API experience.
- **Workers** perform dataset validation, training, unlearning, and evaluation on local CPU or remote GPU infrastructure.
- **PostgreSQL** is the system of record and durable job queue.
- The **artifact store** holds datasets, model state, checkpoints, exclusion lists, and evaluation artifacts. Local development uses the filesystem; the hosted design targets an S3-compatible store.

Workers only make outbound REST calls. They do not access PostgreSQL, and the control plane never loads model weights or dataset rows.

```text
Browser ── /v1 REST ──> Go control plane ──> PostgreSQL
                              │                    ▲
                              │ artifact metadata  │ claim/lease state
                              ▼                    │
                         Artifact store <── Python workers
                                           claim · execute · report
```

## What the product supports

- Project, dataset, and model registries with append-only version lineage.
- Parquet upload and worker-side schema/data validation before training.
- Standard and SISA model training from bounded model templates.
- Unified repair requests:
  - **Forget:** remove the influence of selected sample IDs.
  - **Rollback:** promote a safe prior model version.
  - **Drift:** evaluate an uploaded batch and create a system-requested repair when triggered.
- Pluggable unlearning strategies with declared hardware, compatibility, parameters, and guarantees.
- Platform-owned evidence for utility, influence reduction, membership-inference signals, and backdoor probes.
- Human approval with separation of duties: a repair requester cannot approve the same repair.
- Pull-based jobs with admission limits, leases, attempt fencing, heartbeats, checkpoints, retries, cancellation, and stale-worker rejection.
- Role-based access and an append-only audit trail.

## End-to-end lifecycle

```text
Create project and model
        ↓
Upload Parquet dataset → validate → create dataset version
        ↓
Train on a worker → evaluate → admin promotes model version
        ↓
Submit forget, rollback, or drift repair
        ↓
Resolve eligible strategy → validate job → worker executes
        ↓
Run platform evaluation → review evidence
        ↓
Different admin approves → atomically promote candidate versions
```

Repair candidates never become current automatically. Approval rechecks model head, lineage, required guarantee, evaluation policy, and rollback safety in one transaction. If the base version moved while a repair was running, approval fails instead of promoting stale work.

## Roles

| Role | Access |
|---|---|
| `viewer` | View projects, models, versions, repairs, jobs, strategies, and safe audit records. |
| `operator` | Viewer access plus create data/model workflows, training jobs, and repair requests. |
| `admin` | Operator access plus manage users/workers/strategies and promote, approve, or reject results. |

Authentication uses bearer JWTs. Worker tokens and user tokens are separate credential types and cannot be used interchangeably. The product currently targets a single organization; project-level tenancy is not implemented.

## Strategies

Strategies run only inside workers and are registered disabled by default. An administrator must explicitly enable a version before use.

| Strategy | Hardware | Guarantee | Training compatibility | State |
|---|---|---|---|---|
| SISA | CPU | Exact on its approved shard-retrain path | SISA | Implemented |
| Gradient reversal | CPU | Approximate | Standard | Implemented |
| Fisher diagonal | CPU | Approximate | Standard | Implemented |
| Fine-tune | GPU | Not executable | — | Stub |
| Full retrain | GPU | Not executable | — | Stub |

The stored result records the actual strategy path and guarantee. A request requiring `exact` fails rather than accepting an approximate fallback. Membership-inference output is supporting evidence, not proof of removal.

## Run locally

### Prerequisites

- Linux or WSL2
- Go matching [`go.mod`](go.mod) (currently 1.27.4)
- Python 3.11+ and `uv`
- Node.js and npm
- Docker Engine with Compose v2
- `make`, `git`, `curl`, OpenSSL, and a C compiler

Install the locked dependencies:

```bash
go mod download
go mod verify

(cd worker-runtime && uv sync --frozen)
(cd frontend && npm ci --ignore-scripts)
```

For a new checkout, choose a verified, digest-pinned PostgreSQL image and initialize the application:

```bash
export POSTGRES_IMAGE='postgres:<major>@sha256:<verified-64-hex-digest>'
make init
```

`make init` creates the protected local environment, starts PostgreSQL, reconciles database roles, applies migrations, creates the bootstrap identities, and builds the embedded frontend. It is idempotent and preserves existing credentials and data.

Start the application in separate terminals:

```bash
# Terminal 1: API and embedded web app on 127.0.0.1:8080
make serve

# Terminal 2: prepare local demo identities, worker token, strategies, and assets
make demo-setup
make worker-host
```

Open <http://127.0.0.1:8080>. Protected demo credentials and generated assets are stored with restricted permissions under `.data/demo/`; never commit or copy them into logs.

For frontend development, run Vite in a third terminal and open <http://127.0.0.1:5173>:

```bash
cd frontend
npm run dev
```

Vite proxies `/v1` to the control plane. In the embedded mode, the Go server serves the compiled SPA directly and Vite is not required.

### Exercise the product

The deterministic [manual UI demo](demo-assets/manual-ui/README.md) covers the complete browser flow:

1. Create a project and a templated model.
2. Upload and validate the supplied synthetic Parquet dataset.
3. Train a standard or SISA model on the local worker.
4. Promote the trained version with an administrator distinct from the experiment creator.
5. Submit a forget repair using the supplied poisoned/backdoor sample IDs.
6. Review the repair evidence and approve it with a different administrator.
7. Inspect the resulting model lineage, job history, and audit records.

The repository also provides unmocked API demos:

```bash
make demo          # evidence-first training, forget, approval, and audit flow
make demo-drift    # drift and regression routing, human-approved rollback, no-forget invariant (ADR-0015)
make demo-fault    # kill -9 a worker mid-job; another worker resumes from the checkpoint
```

These demos write persistent development records. Use `make demo-clean` to clean only interrupted demo state.

## Development commands

| Command | Purpose |
|---|---|
| `make dev` | Start PostgreSQL and preserve its existing volume. |
| `make serve` | Start the control plane and embedded UI. |
| `make worker-host` | Start a local worker in the foreground. |
| `make doctor` | Check database, schema, admin, artifacts, worker configuration, and plugins. |
| `make check-config` | Validate configuration without starting a server. |
| `make test` | Run Go race/unit, Python, and frontend unit tests. |
| `make test-int` | Run integration tests against PostgreSQL. |
| `make lint` | Run Go, Python, security, TypeScript, and ESLint checks. |
| `make build` | Build the SPA and compile all Go packages with the UI embedded. |
| `make check` | Run the standard supply-chain, format, lint, test, integration, and build gates. |
| `make down` | Stop local services while preserving data. |
| `make reset` | Delete local database volumes and `.data/` after confirmation. |

See the [Make command contract](docs/make-commands.md) for prerequisites, side effects, and ownership of every target.

## Architecture and repository map

| Path | Responsibility |
|---|---|
| `control-plane/` | Go API, authentication, policy, repair orchestration, scheduling, persistence, audit, and health. |
| `worker-runtime/` | Python worker client, execution runtime, validation, evaluation, checkpointing, and artifact access. |
| `plugins/unlearning_strategies/` | Versioned strategy packages and immutable manifests. |
| `contracts/` | Shared wire schemas, enums, model templates, metric catalogue, and error codes. |
| `frontend/` | React/Vite SPA embedded into the Go binary for release builds. |
| `configs/` | Non-secret example profiles; the running control plane currently uses Go defaults and validated environment settings for evaluation. |
| `deploy/` | Local deployment definitions and operational notes. |
| `scripts/` | Setup, verification, synthetic-data, and end-to-end demo tooling. |

The contract boundary is intentional: Go and Python share wire contracts, not runtime code. Contract changes start in `contracts/`, include a version bump when required, and update both sides together.

## Product invariants

- PostgreSQL is the source of truth and job queue; workers never connect to it directly.
- Dataset and model versions are append-only. Head changes use optimistic concurrency.
- Sample IDs are accepted only in the repair request and stored in restricted ID-list artifacts; they are excluded from logs, audit metadata, and normal database columns.
- Every dataset read during repair applies the cumulative exclusion list and fails closed if that list is unavailable.
- Model artifacts use safe formats (`safetensors`, JSON, and Parquet); pickle-based loading is prohibited.
- Worker results are schema-validated, size-bounded, and accepted only for the active lease and attempt.
- Audit records are committed in the same transaction as the state change and cannot be updated or deleted by the application role.
- Local development binds services to loopback. Hosted deployments require TLS termination, managed PostgreSQL, and private encrypted object storage.

## Further reference

- [Build and runtime guide](BUILD.md) — detailed setup, development modes, smoke checks, and troubleshooting.
- [Product architecture](docs/lethe.md) — workflow semantics, state model, failure handling, and design decisions.
- [Security model](SECURITY.md) — mandatory trust-boundary, data-handling, authentication, artifact, and runtime rules.
- [Deployment notes](deploy/README.md) — credential rotation, database grants, storage lifecycle, and hosted gaps.
- [Testing guide](docs/testing.md) — test scopes and verification workflows.
