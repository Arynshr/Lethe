#!/usr/bin/env bash
# Generates secrets into .env (0600) without printing them, starts Postgres, creates DB roles.
# Requires: POSTGRES_IMAGE (tag@sha256 digest, verified by you against the registry), openssl, docker.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${POSTGRES_IMAGE:?set POSTGRES_IMAGE=postgres:<major>@sha256:<digest> (verify from the registry)}"
# CI variables and pasted values often carry a trailing newline/CR/space that no glob or ^$ regex will accept: normalize first.
POSTGRES_IMAGE="$(printf '%s' "$POSTGRES_IMAGE" | tr -d '[:space:]')"; export POSTGRES_IMAGE
if [[ ! "$POSTGRES_IMAGE" =~ ^([a-z0-9._:/-]+/)?postgres:[0-9][0-9A-Za-z._-]*@sha256:[0-9a-f]{64}$ ]]; then
  # An image reference is not a secret; ${var@Q} exposes hidden characters so the cause is visible.
  echo "POSTGRES_IMAGE must be pinned by sha256 digest (length ${#POSTGRES_IMAGE}, value ${POSTGRES_IMAGE@Q})" >&2; exit 1
fi
if [ -e .env ]; then echo ".env exists; refusing to overwrite (use make reset)"; exit 1; fi
rnd() { openssl rand -hex 24; }
PG=$(rnd); APP=$(rnd); MIG=$(rnd); JWT=$(openssl rand -base64 48 | tr -d '\n'); ADM=$(rnd)
umask 077
{
  echo "POSTGRES_IMAGE=$POSTGRES_IMAGE"
  echo "POSTGRES_PASSWORD=$PG"
  echo "LETHE_APP_DB_PASSWORD=$APP"
  echo "LETHE_MIGRATOR_DB_PASSWORD=$MIG"
  echo "DATABASE_URL=postgres://lethe_app:$APP@127.0.0.1:5432/lethe?sslmode=disable"
  echo "MIGRATOR_DATABASE_URL=postgres://lethe_migrator:$MIG@127.0.0.1:5432/lethe?sslmode=disable"
  echo "LETHE_BOOTSTRAP_ADMIN_EMAIL=admin@lethe.local"
  echo "LETHE_BOOTSTRAP_ADMIN_PASSWORD=$ADM"
  echo "JWT_SIGNING_KEY=$JWT"
  echo "LETHE_JWT_AUDIENCE=lethe-dev"
} > .env
docker compose -f deploy/compose.dev.yml --env-file .env up -d --wait postgres
# Passwords are read from the container env inside psql; never passed as CLI args.
docker compose -f deploy/compose.dev.yml --env-file .env exec -T postgres psql -U postgres -d lethe -v ON_ERROR_STOP=1 <<'SQL'
\set app_pw `printenv LETHE_APP_DB_PASSWORD`
\set mig_pw `printenv LETHE_MIGRATOR_DB_PASSWORD`
CREATE ROLE lethe_migrator LOGIN PASSWORD :'mig_pw' NOSUPERUSER NOCREATEROLE NOCREATEDB NOBYPASSRLS;
CREATE ROLE lethe_app LOGIN PASSWORD :'app_pw' NOSUPERUSER NOCREATEROLE NOCREATEDB NOBYPASSRLS;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT CREATE, USAGE ON SCHEMA public TO lethe_migrator;
GRANT USAGE ON SCHEMA public TO lethe_app;
SQL
echo "setup complete (secrets written to .env, not printed)"
