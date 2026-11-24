#!/usr/bin/env bash
# Phase 1 fault demo (real server + real workers, public API only):
# worker A is killed with `kill -9` mid-job → job goes stale → requeued → a DIFFERENT worker (B, separate token
# and workdir) resumes from A's last checkpoint → exactly one model version; A's late calls are rejected (409).
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/demo_processes.sh
[ -f .env ] && { set -a; . ./.env; set +a; }
: "${DATABASE_URL:?}" "${MIGRATOR_DATABASE_URL:?}" "${JWT_SIGNING_KEY:?}" "${LETHE_BOOTSTRAP_ADMIN_PASSWORD:?}" "${LETHE_JWT_AUDIENCE:?}"
PORT="${LETHE_FAULT_PORT:-18081}"; API="http://127.0.0.1:$PORT"
demo_process_begin demo-fault
W=$DEMO_RUN_WORKDIR
export LETHE_ARTIFACT_DIR="$W/artifacts" LETHE_LISTEN_ADDR="127.0.0.1:$PORT" LETHE_ADMISSION_LIMIT=1
export LETHE_STALE_AFTER_S=6 LETHE_SWEEP_INTERVAL_S=1   # short windows so the demo is quick; production defaults are 90 s / 15 s
cleanup() { demo_process_stop_current; }
trap cleanup EXIT
fail() { echo "FAULT DEMO FAIL: $*" >&2; [ -f "$W/server.log" ] && tail -5 "$W/server.log" >&2; exit 1; }
ok() { echo "ok  - $*"; }
py() { python3 -c "import sys,json; d=json.load(sys.stdin); print(eval(sys.argv[1]))" "$1"; }
SISA_VERSION=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["version"])' \
  plugins/unlearning_strategies/sisa/lethe_sisa/manifest.json)
http() {
  local m=$1 p=$2 t=${3:-} d=${4:-}; shift $(( $# > 4 ? 4 : $# ))
  local args=(-s -o "$W/body" -w '%{http_code}' -X "$m" "$API$p")
  [ -n "$t" ] && args+=(-H "Authorization: Bearer $t")
  if [ "${d:0:1}" = "@" ]; then args+=(-H 'Content-Type: application/octet-stream' --data-binary "$d")
  elif [ -n "$d" ]; then args+=(-H 'Content-Type: application/json' -d "$d"); fi
  CODE=$(curl "${args[@]}" "$@"); BODY=$(cat "$W/body")
}
expect() { [ "$CODE" = "$1" ] || fail "$2: got $CODE want $1 ($BODY)"; ok "$2 → $CODE"; }
wait_for() { local n=$1; shift; for _ in $(seq 1 "$n"); do "$@" && return 0; sleep 1; done; return 1; }

PY="$(uv run --project worker-runtime python -c 'import sys; print(sys.executable)')"   # run python directly so $! is the worker itself
start_worker() { # token workdir log → WPID
  ( export LETHE_WORKER_TOKEN="$1" LETHE_API_URL="$API" LETHE_INSECURE_LOCAL=1 LETHE_WORKDIR="$2"; exec setsid "$PY" -m lethe_worker >"$3" 2>&1 ) &
  WPID=$!; demo_process_track "$WPID" worker
}

BIN="${LETHE_SERVER_BIN:-}"; if [ -z "$BIN" ]; then go build -o "$W/server" ./control-plane/cmd/server; BIN="$W/server"; fi
MIGRATOR_DATABASE_URL="$MIGRATOR_DATABASE_URL" "$BIN" migrate >/dev/null
LETHE_BOOTSTRAP_ADMIN_EMAIL="${LETHE_BOOTSTRAP_ADMIN_EMAIL:-admin@lethe.local}" "$BIN" bootstrap-admin >/dev/null || [ $? -eq 3 ] || fail "bootstrap-admin"
setsid "$BIN" serve >"$W/server.log" 2>&1 & demo_process_track "$!" server
wait_for 50 curl -sf "$API/readyz" >/dev/null || fail "server did not become ready"

http POST /v1/auth/login "" "{\"email\":\"${LETHE_BOOTSTRAP_ADMIN_EMAIL:-admin@lethe.local}\",\"password\":\"$LETHE_BOOTSTRAP_ADMIN_PASSWORD\"}"; expect 200 "admin login"
ADMIN=$(echo "$BODY" | py "d['token']")
OPPW="Op-$(openssl rand -hex 12)"; OPEMAIL="op-$(openssl rand -hex 3)@lethe.local"
http POST /v1/users "$ADMIN" "{\"email\":\"$OPEMAIL\",\"password\":\"$OPPW\",\"role\":\"operator\"}"; expect 201 "operator created"
http POST /v1/auth/login "" "{\"email\":\"$OPEMAIL\",\"password\":\"$OPPW\"}"; OP=$(echo "$BODY" | py "d['token']")
for who in a b; do
  http POST /v1/workers "$ADMIN" "{\"name\":\"fault-$who-$(openssl rand -hex 3)\",\"backend_type\":\"local\"}"; expect 201 "worker $who created"
  eval "WTOK_${who^^}=$(echo "$BODY" | py "d['token']")"
done

uv run --project worker-runtime python - "$W/data.safetensors" <<'PY'
import sys
import numpy as np
from safetensors.numpy import save_file
r = np.random.default_rng(7)  # synthetic, generated at demo time (SEC-DATA-12)
x = np.vstack([r.normal(-2, 1, (100, 4)), r.normal(2, 1, (100, 4))]).astype(np.float32)
save_file({"X": x, "y": np.array([0] * 100 + [1] * 100, dtype=np.int64)}, sys.argv[1])
PY
http POST /v1/projects "$OP" '{"name":"fault"}'; PROJ=$(echo "$BODY" | py "d['id']")
http POST /v1/datasets "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"toy\"}"; DS=$(echo "$BODY" | py "d['id']")
http POST "/v1/datasets/$DS/versions" "$OP" "@$W/data.safetensors"; expect 201 "dataset uploaded"; DSV=$(echo "$BODY" | py "d['id']")
http POST /v1/models "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"clf\"}"; MODEL=$(echo "$BODY" | py "d['id']")

start_worker "$WTOK_A" "$W/work-a" "$W/worker-a.log"; WPID_A=$WPID
SID=""; for _ in $(seq 1 30); do
  http GET /v1/strategies "$ADMIN"; SID=$(echo "$BODY" | py "next((i['id'] for i in d['items'] if i['name']=='sisa' and i['version']=='$SISA_VERSION'),'')")
  [ -n "$SID" ] && break; sleep 1; done
[ -n "$SID" ] || fail "worker A did not register sisa"
http POST "/v1/strategies/$SID/enable" "$ADMIN" '{}'; expect 200 "sisa enabled"

# 8 shards × 1.5 s pacing ≈ 12 s of work, checkpointed after every shard
EXPS="{\"project_id\":\"$PROJ\",\"model_id\":\"$MODEL\",\"dataset_version_id\":\"$DSV\",\"backend_type\":\"local\",\"strategy_id\":\"$SID\",\"params\":{\"seed\":3,\"max_iter\":100,\"shards\":8,\"shard_delay_ms\":1500}}"
http POST /v1/experiments "$OP" "$EXPS"; expect 202 "SISA job submitted"; JOB=$(echo "$BODY" | py "d['job_id']")
has_cp() { http GET "/v1/jobs/$JOB" "$OP"; [ "$(echo "$BODY" | py "d['status']+'/'+str(d['has_checkpoint'])")" = "running/True" ]; }
wait_for 60 has_cp || fail "worker A never reported a checkpoint"; ok "worker A running with a reported checkpoint"

kill -9 "$WPID_A"; ok "worker A killed with SIGKILL mid-job"
start_worker "$WTOK_B" "$W/work-b" "$W/worker-b.log"
done_job() { http GET "/v1/jobs/$JOB" "$OP"; s=$(echo "$BODY" | py "d['status']"); [ "$s" != failed ] || fail "job failed after takeover: $BODY"; [ "$s" = succeeded ]; }
wait_for 90 done_job || fail "worker B did not finish the job (status: $(echo "$BODY" | py "d['status']"))"; ok "job succeeded after takeover"

[ "$(echo "$BODY" | py "d['attempt']")" -ge 2 ] || fail "job should be on attempt >= 2"; ok "completed on attempt $(echo "$BODY" | py "d['attempt']")"
[ "$(echo "$BODY" | py "d['metrics']['shards_resumed'] >= 1")" = True ] || fail "worker B restarted from scratch instead of resuming"; ok "resumed from checkpoint (shards_resumed=$(echo "$BODY" | py "d['metrics']['shards_resumed']"))"
http GET "/v1/models/$MODEL/versions" "$OP"; [ "$(echo "$BODY" | py "len(d['items'])")" = 1 ] || fail "duplicate side effects: $BODY"; ok "exactly one model version (no duplicate artifacts)"

http POST "/v1/worker/jobs/$JOB/heartbeat" "$WTOK_A" '{"attempt":1,"elapsed_ms":1}'; expect 409 "zombie heartbeat from worker A rejected"
http POST "/v1/worker/jobs/$JOB/fail" "$WTOK_A" '{"attempt":1,"code":"internal","message":"zombie"}'; expect 409 "zombie fail from worker A rejected"
http GET "/v1/jobs/$JOB" "$OP"; [ "$(echo "$BODY" | py "d['status']")" = succeeded ] || fail "zombie changed a terminal job"; ok "terminal state unchanged"

http GET "/v1/audit-logs?limit=200" "$OP"
for a in job_stale job_retry_queued job_complete stale_attempt_rejected; do
  echo "$BODY" | py "'$a' in [i['action'] for i in d['items']]" | grep -q True || fail "audit missing $a"; done
ok "audit trail: stale → retry queued → complete; zombie rejections recorded"
grep -q "$WTOK_A\|$WTOK_B\|$OPPW\|$LETHE_BOOTSTRAP_ADMIN_PASSWORD" "$W/server.log" "$W/worker-a.log" "$W/worker-b.log" && fail "secret found in logs"; ok "no secrets in logs"
echo "PHASE 1 FAULT DEMO PASSED"
