#!/usr/bin/env bash
# Release admission capacity left by interrupted local demos. This intentionally
# preserves terminal jobs and every job not owned by the generated demo operator.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/demo_processes.sh

# Stop registered process groups before changing their database leases or tokens.
demo_process_stop_all

[ -f .env ] || { echo "demo cleanup: .env is required" >&2; exit 1; }
COMPOSE=(docker compose -f deploy/compose.dev.yml --env-file .env)
SISA_VERSION=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["version"])' \
	plugins/unlearning_strategies/sisa/lethe_sisa/manifest.json)

if ! "${COMPOSE[@]}" ps --status running --services | grep -qx postgres; then
	echo "demo cleanup: postgres is not running (run make dev first)" >&2
	exit 1
fi

# A fresh database has nothing to release; each demo applies migrations afterward.
if [ "$("${COMPOSE[@]}" exec -T postgres psql -U postgres -d lethe -qAtc \
	"SELECT to_regclass('public.jobs') IS NOT NULL")" != t ]; then
	echo "demo cleanup: no admission queue yet"
	exit 0
fi

cancelled=$("${COMPOSE[@]}" exec -T postgres psql -U postgres -d lethe -v ON_ERROR_STOP=1 \
	-v sisa_version="$SISA_VERSION" -qAt <<'SQL'
BEGIN;
SELECT pg_advisory_xact_lock(hashtext('admission:local'));
WITH updated AS (
	UPDATE workers
	SET revoked_at = now()
	WHERE revoked_at IS NULL
	  AND (name ~ '^demo-worker-[0-9a-f]{6}$' OR name ~ '^fault-[ab]-[0-9a-f]{6}$')
	RETURNING id
), tokens AS (
	UPDATE worker_tokens t
	SET revoked_at = now()
	FROM updated u
	WHERE t.worker_id = u.id AND t.revoked_at IS NULL
	RETURNING t.worker_id
), audited AS (
	INSERT INTO audit_logs (id, action, resource_type, resource_id, metadata)
	SELECT md5(random()::text || clock_timestamp()::text || id::text)::uuid,
	       'worker_revoke', 'worker', id, '{}'::jsonb
	FROM updated
	RETURNING resource_id
)
SELECT 'worker:' || resource_id FROM audited;
WITH targets AS MATERIALIZED (
	SELECT j.id, j.created_by, j.status
	FROM jobs j
	JOIN users u ON u.id = j.created_by
	JOIN experiments e ON e.job_id = j.id
	JOIN projects p ON p.id = e.project_id
	WHERE j.backend_type = 'local'
	  AND j.type = 'train'
	  AND j.status IN ('queued', 'running')
	  AND u.email ~ '^op-[0-9a-f]{6}@lethe[.]local$'
	  AND p.name IN ('demo', 'fault')
	FOR UPDATE OF j
), updated AS (
	UPDATE jobs j
	SET status = 'cancelled', updated_at = now()
	FROM targets t
	WHERE j.id = t.id
	RETURNING j.id, j.created_by, t.status
), audited AS (
	INSERT INTO audit_logs (id, actor_id, action, resource_type, resource_id, metadata)
	SELECT md5(random()::text || clock_timestamp()::text || id::text)::uuid,
	       created_by, 'job_cancel', 'job', id, jsonb_build_object('from', status)
	FROM updated
	RETURNING resource_id
)
SELECT 'job:' || resource_id FROM audited;
WITH updated AS (
	UPDATE unlearning_strategies
	SET enabled = false
	WHERE name = 'sisa' AND version = :'sisa_version' AND enabled
	RETURNING id
), audited AS (
	INSERT INTO audit_logs (id, action, resource_type, resource_id, metadata)
	SELECT md5(random()::text || clock_timestamp()::text || id::text)::uuid,
	       'strategy_disable', 'strategy', id, '{}'::jsonb
	FROM updated
	RETURNING resource_id
)
SELECT 'strategy:' || resource_id FROM audited;
COMMIT;
SQL
)

job_count=$(printf '%s\n' "$cancelled" | awk '/^job:[0-9a-f-]{36}$/ { n++ } END { print n + 0 }')
worker_count=$(printf '%s\n' "$cancelled" | awk '/^worker:[0-9a-f-]{36}$/ { n++ } END { print n + 0 }')
strategy_count=$(printf '%s\n' "$cancelled" | awk '/^strategy:[0-9a-f-]{36}$/ { n++ } END { print n + 0 }')
echo "demo cleanup: stopped tracked processes, revoked $worker_count demo worker(s), cancelled $job_count abandoned job(s), disabled $strategy_count demo strategy entry"
