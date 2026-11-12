#!/usr/bin/env bash
# Runs tagged integration tests with test-only DB credentials derived from .env (never printed).
set -euo pipefail
cd "$(dirname "$0")/.."
set -a; . ./.env; set +a
export LETHE_TEST_SUPERUSER_URL="postgres://postgres:${POSTGRES_PASSWORD}@127.0.0.1:5432/postgres?sslmode=disable"
export LETHE_TEST_MIGRATOR_PASSWORD="$LETHE_MIGRATOR_DB_PASSWORD" LETHE_TEST_APP_PASSWORD="$LETHE_APP_DB_PASSWORD"
if [ "$#" -gt 0 ] && [ "${1#-}" != "$1" ]; then exec go test -race -count=1 -tags integration "$@" ./control-plane/internal/store/; fi
exec go test -race -count=1 -tags integration "${@:-./...}"
