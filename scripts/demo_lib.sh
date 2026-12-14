#!/usr/bin/env bash
# Shared harness for the scripted demos: real control plane + real worker against the local Postgres, public API only.
# Source it after setting DEMO_NAME (^[a-z0-9-]+$) and DEMO_PORT; optional DEMO_START_WORKER=0 to start workers by hand.
# Provides: fail ok py http expect wait_for login mkuser start_worker, tokens $ADMIN $OP $ADA $ADB, $W, $API, $WTOK.
# (demo_evidence.sh keeps its own copy of this boot sequence because it is the CI-gated demo; keep them in step.)
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
source scripts/demo_processes.sh
[ -f .env ] && { set -a; . ./.env; set +a; }
: "${DEMO_NAME:?}" "${DEMO_PORT:?}"
: "${DATABASE_URL:?}" "${MIGRATOR_DATABASE_URL:?}" "${JWT_SIGNING_KEY:?}" "${LETHE_BOOTSTRAP_ADMIN_PASSWORD:?}" "${LETHE_JWT_AUDIENCE:?}"
PORT="${LETHE_DEMO_PORT:-$DEMO_PORT}"; API="http://127.0.0.1:$PORT"
demo_process_begin "$DEMO_NAME"
W=$DEMO_RUN_WORKDIR
export LETHE_ARTIFACT_DIR="$W/artifacts" LETHE_LISTEN_ADDR="127.0.0.1:$PORT" LETHE_ADMISSION_LIMIT="${LETHE_ADMISSION_LIMIT:-4}"
trap 'demo_process_stop_current' EXIT
fail() { echo "DEMO FAIL: $*" >&2; exit 1; }
ok() { echo "ok  - $*"; }
py() { python3 -c "import sys,json; d=json.load(sys.stdin); print(eval(sys.argv[1]))" "$1"; }
http() { # method path token [json|@file] → CODE, BODY
  local m=$1 p=$2 t=${3:-} d=${4:-}; local args=(-s -o "$W/body" -w '%{http_code}' -X "$m" "$API$p")
  [ -n "$t" ] && args+=(-H "Authorization: Bearer $t")
  if [ "${d:0:1}" = "@" ]; then
    local content_type=application/octet-stream
    [[ "$d" == *.json ]] && content_type=application/json
    args+=(-H "Content-Type: $content_type" --data-binary "$d")
  elif [ -n "$d" ]; then args+=(-H 'Content-Type: application/json' -d "$d"); fi
  args+=("${@:5}")
  CODE=$(curl "${args[@]}"); BODY=$(cat "$W/body")
}
expect() { [ "$CODE" = "$1" ] || fail "$2: got $CODE want $1 ($BODY)"; ok "$2 → $CODE"; }
wait_for() { # description timeout_s path token python-expr-on-d  (polls GET)
  local what=$1 limit=$2 path=$3 tok=$4 expr=$5 end=$((SECONDS+$2))
  while [ $SECONDS -lt $end ]; do
    http GET "$path" "$tok"
    [ "$CODE" = 200 ] && [ "$(echo "$BODY" | py "$expr" 2>/dev/null || echo False)" = True ] && { ok "$what"; return 0; }
    sleep 2
  done
  fail "timeout waiting for: $what (last: $CODE ${BODY:0:300})"
}
login() { http POST /v1/auth/login "" "{\"email\":\"$1\",\"password\":\"$2\"}"; expect 200 "login $3"; echo "$BODY" | py "d['token']" > "$W/tok.$3"; }
mkuser() { http POST /v1/users "$ADMIN" "{\"email\":\"$1\",\"password\":\"$2\",\"role\":\"$3\"}"; expect 201 "user $4 created"; login "$1" "$2" "$4"; }

BIN="${LETHE_SERVER_BIN:-}"; if [ -z "$BIN" ]; then go build -o "$W/server" ./control-plane/cmd/server; BIN="$W/server"; fi
MIGRATOR_DATABASE_URL="$MIGRATOR_DATABASE_URL" "$BIN" migrate >/dev/null
AEMAIL="${LETHE_BOOTSTRAP_ADMIN_EMAIL:-admin@lethe.local}"
LETHE_BOOTSTRAP_ADMIN_EMAIL="$AEMAIL" "$BIN" bootstrap-admin >/dev/null || [ $? -eq 3 ] || fail "bootstrap-admin"
setsid "$BIN" serve >"$W/server.log" 2>&1 & demo_process_track "$!" server
for _ in $(seq 1 50); do curl -sf "$API/readyz" >/dev/null && break; sleep 0.2; done
http GET /readyz; expect 200 readyz

login "$AEMAIL" "$LETHE_BOOTSTRAP_ADMIN_PASSWORD" root; ADMIN=$(cat "$W/tok.root")
mkuser "op-$(openssl rand -hex 3)@lethe.local" "Op-$(openssl rand -hex 12)" operator op; OP=$(cat "$W/tok.op")
mkuser "ada-$(openssl rand -hex 3)@lethe.local" "Ad-$(openssl rand -hex 12)" admin ada; ADA=$(cat "$W/tok.ada")
mkuser "adb-$(openssl rand -hex 3)@lethe.local" "Ad-$(openssl rand -hex 12)" admin adb; ADB=$(cat "$W/tok.adb")

# Worker + strategies (registered disabled; admin enables the three CPU strategies).
http POST /v1/workers "$ADMIN" "{\"name\":\"$DEMO_NAME-$(openssl rand -hex 3)\",\"backend_type\":\"local\"}"; expect 201 "worker created"
WTOK=$(echo "$BODY" | py "d['token']")
python3 - "$W/manifests.json" plugins/unlearning_strategies/*/*/manifest.json <<'PY'
import json, pathlib, sys
pathlib.Path(sys.argv[1]).write_text(json.dumps({"manifests": [json.loads(pathlib.Path(p).read_text()) for p in sys.argv[2:]]}), encoding="utf-8")
PY
http POST /v1/worker/strategies "$WTOK" "$(cat "$W/manifests.json")"; expect 200 "strategies registered (disabled)"
http GET /v1/strategies "$ADMIN"; expect 200 "strategy list"
echo "$BODY" | py "'\n'.join(i['id'] for i in d['items'] if i['name'] in ('sisa','gradient_reversal','fisher_diag','nb_decrement') and not i['enabled'])" \
  | while IFS= read -r sid; do [ -z "$sid" ] || curl -fsS -X POST "$API/v1/strategies/$sid/enable" -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' -d '{}' >/dev/null; done
ok "CPU strategies enabled by admin"

printf 'LETHE_WORKER_TOKEN=%s\n' "$WTOK" > "$W/.env.worker"; chmod 600 "$W/.env.worker"
PYBIN=$(uv run --project worker-runtime python -c 'import sys; print(sys.executable)')
start_worker() { # starts one worker process; sets WORKER_PID
  ( set -a; . "$W/.env.worker"; set +a
    LETHE_API_URL="$API" LETHE_INSECURE_LOCAL=1 LETHE_WORKDIR="$W/work" exec setsid "$PYBIN" -m lethe_worker >>"$W/worker.log" 2>&1 ) &
  WORKER_PID=$!; demo_process_track "$WORKER_PID" worker
}
[ "${DEMO_START_WORKER:-1}" = 1 ] && start_worker


# --- seeding helpers -------------------------------------------------------------------------------------------------
params_for() { # template → JSON params from the catalogue defaults (+ the fixed worker-side knobs), optional overrides in $2
  local over=${2:-}; [ -n "$over" ] || over='{}'   # (not ${2:-{}}: bash would end the expansion at the first brace)
  http GET /v1/model-templates "$OP"
  echo "$BODY" | OVERRIDES="$over" python3 -c "import os,sys,json; d=json.load(sys.stdin); t=[t for t in d['templates'] if t['name']=='$1'][0]; p={k:(r.get('default', (r.get('enum') or [''])[0])) for k,r in t['parameter_schema'].items()}; p.update(max_iter=100, shard_delay_ms=0, shards=0); p.update(json.loads(os.environ['OVERRIDES'])); print(json.dumps(p))"
}
make_model() { # project name template mode → MODEL_ID
  http POST /v1/models "$OP" "{\"project_id\":\"$1\",\"name\":\"$2\",\"template_name\":\"$3\",\"template_version\":\"1\",\"training_mode\":\"$4\"}"; expect 201 "model $2 created"
  MODEL_ID=$(echo "$BODY" | py "d['id']")
}
train_version() { # project model dataset_version template idem-key [params-override-json] → VER (ready, baseline recorded)
  local over=${6:-}; [ -n "$over" ] || over='{}'
  local params; params=$(params_for "$4" "$over")
  http POST /v1/experiments "$OP" "{\"project_id\":\"$1\",\"model_id\":\"$2\",\"dataset_version_id\":\"$3\",\"backend_type\":\"local\",\"template_name\":\"$4\",\"template_version\":\"1\",\"training_mode\":\"standard\",\"params\":$params}" -H "Idempotency-Key: $5"
  expect 202 "train $5 submitted"; local job; job=$(echo "$BODY" | py "d['id'] if 'id' in d else d['job_id']")
  wait_for "train $5 succeeded" 300 "/v1/jobs/$job" "$OP" "d['status']=='succeeded'"
  wait_for "version ready ($5)" 60 "/v1/models/$2/versions" "$OP" "any(v['status']=='ready' for v in d['items'])"
  VER=$(echo "$BODY" | py "sorted([v for v in d['items'] if v['status']=='ready'], key=lambda v: v['version_no'])[-1]['id']")
  wait_for "baseline recorded ($5)" 300 "/v1/model-versions/$VER/evaluations" "$OP" "any(e['evaluation_kind']=='baseline' and e['status']=='succeeded' for e in d['items'])"
}
promote() { http POST "/v1/model-versions/$1/promote" "$ADA"; [ "$CODE" = 200 ] || [ "$CODE" = 204 ] || fail "promote: $CODE $BODY"; ok "$2 promoted"; }
