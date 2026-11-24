#!/usr/bin/env bash
# Host-process worker for fast iteration (loopback + --insecure-local). The demo token is preferred when present.
set -euo pipefail
cd "$(dirname "$0")/.."
worker_env="${LETHE_WORKER_ENV:-.env.worker}"
if [ ! -f "$worker_env" ] && [ -f .data/demo/worker.env ]; then
  worker_env=.data/demo/worker.env
fi
[ -f "$worker_env" ] || { echo "worker-host: run make demo-setup or create .env.worker first" >&2; exit 1; }
set -a; . "$worker_env"; set +a
export LETHE_API_URL="${LETHE_API_URL:-http://127.0.0.1:8080}" LETHE_INSECURE_LOCAL=1
export LETHE_ARTIFACT_DIR="${LETHE_ARTIFACT_DIR:-$PWD/.data/artifacts}"
if [ "${1:-}" = --check ]; then
  exec uv run --project worker-runtime python - <<'PY'
from lethe_worker.config import load
from lethe_worker.strategies import discover

load()
strategies = discover()
if not strategies:
    raise SystemExit("worker check failed: no installed strategies")
print(f"worker config ok; {len(strategies)} installed strategies")
PY
fi
exec uv run --project worker-runtime python -m lethe_worker
