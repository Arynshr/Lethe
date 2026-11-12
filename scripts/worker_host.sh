#!/usr/bin/env bash
# Host-process worker for fast iteration (loopback + --insecure-local). Token comes from .env.worker (0600).
set -euo pipefail
cd "$(dirname "$0")/.."
set -a; . ./.env.worker; set +a
export LETHE_API_URL="${LETHE_API_URL:-http://127.0.0.1:8080}" LETHE_INSECURE_LOCAL=1
export LETHE_ARTIFACT_DIR="${LETHE_ARTIFACT_DIR:-$PWD/.data/artifacts}"
exec uv run --project worker-runtime python -m lethe_worker
