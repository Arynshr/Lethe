#!/usr/bin/env bash
# Phase 3 exit demo: public API only, real server + worker, synthetic data.
# Drift batch -> KS drift_check job -> event -> system-requested rollback repair -> separate admin approves;
# loopback-only /metrics; full_retrain (external hardware required) refused on a CPU-only pool.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/demo_processes.sh
[ -f .env ] && { set -a; . ./.env; set +a; }
: "${DATABASE_URL:?}" "${MIGRATOR_DATABASE_URL:?}" "${JWT_SIGNING_KEY:?}" "${LETHE_BOOTSTRAP_ADMIN_PASSWORD:?}" "${LETHE_JWT_AUDIENCE:?}"
PORT="${LETHE_PHASE3_PORT:-18083}"; API="http://127.0.0.1:$PORT"
demo_process_begin demo-phase3
W=$DEMO_RUN_WORKDIR; export LETHE_ARTIFACT_DIR="$W/artifacts" LETHE_LISTEN_ADDR="127.0.0.1:$PORT" LETHE_ADMISSION_LIMIT=1 LETHE_METRICS_ADDR="127.0.0.1:${LETHE_PHASE3_METRICS_PORT:-19093}"
cleanup() { demo_process_stop_current; }
trap cleanup EXIT
fail() { echo "DEMO FAIL: $*" >&2; exit 1; }
ok() { echo "ok  - $*"; }
py() { python3 -c "import sys,json; d=json.load(sys.stdin); print(eval(sys.argv[1]))" "$1"; }
SISA_VERSION=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["version"])' \
  plugins/unlearning_strategies/sisa/lethe_sisa/manifest.json)
http() { # method path token [json|@octet-file] [extra curl args...] → sets CODE and BODY
  local m=$1 p=$2 t=${3:-} d=${4:-}; shift $(( $# > 4 ? 4 : $# ))
  local args=(-s -o "$W/body" -w '%{http_code}' -X "$m" "$API$p")
  [ -n "$t" ] && args+=(-H "Authorization: Bearer $t")
  if [ "${d:0:1}" = "@" ]; then args+=(-H 'Content-Type: application/octet-stream' --data-binary "$d")
  elif [ -n "$d" ]; then args+=(-H 'Content-Type: application/json' -d "$d"); fi
  CODE=$(curl "${args[@]}" "$@"); BODY=$(cat "$W/body")
}
expect() { [ "$CODE" = "$1" ] || fail "$2: got $CODE want $1 ($BODY)"; ok "$2 → $CODE"; }

BIN="${LETHE_SERVER_BIN:-}"; if [ -z "$BIN" ]; then go build -o "$W/server" ./control-plane/cmd/server; BIN="$W/server"; fi
MIGRATOR_DATABASE_URL="$MIGRATOR_DATABASE_URL" "$BIN" migrate >/dev/null
LETHE_BOOTSTRAP_ADMIN_EMAIL="${LETHE_BOOTSTRAP_ADMIN_EMAIL:-admin@lethe.local}" "$BIN" bootstrap-admin >/dev/null || [ $? -eq 3 ] || fail "bootstrap-admin"
setsid "$BIN" serve >"$W/server.log" 2>&1 & demo_process_track "$!" server
for _ in $(seq 1 50); do curl -sf "$API/readyz" >/dev/null && break; sleep 0.2; done
http GET /readyz; expect 200 "readyz"

http GET /v1/projects; expect 401 "unauthenticated read rejected"
http POST /v1/auth/login "" "{\"email\":\"${LETHE_BOOTSTRAP_ADMIN_EMAIL:-admin@lethe.local}\",\"password\":\"$LETHE_BOOTSTRAP_ADMIN_PASSWORD\"}"; expect 200 "admin login"
ADMIN=$(echo "$BODY" | py "d['token']")
OPPW="Op-$(openssl rand -hex 12)"; OPEMAIL="op-$(openssl rand -hex 3)@lethe.local"
http POST /v1/users "$ADMIN" "{\"email\":\"$OPEMAIL\",\"password\":\"$OPPW\",\"role\":\"operator\"}"; expect 201 "operator created"
http POST /v1/auth/login "" "{\"email\":\"$OPEMAIL\",\"password\":\"$OPPW\"}"; expect 200 "operator login"
OP=$(echo "$BODY" | py "d['token']")
http POST /v1/users "$OP" '{"email":"x@y.zz","password":"whatever-pass-123","role":"viewer"}'; expect 403 "operator cannot manage users"
APPW="Ap-$(openssl rand -hex 12)"; APEMAIL="approver-$(openssl rand -hex 3)@lethe.local"
http POST /v1/users "$ADMIN" "{\"email\":\"$APEMAIL\",\"password\":\"$APPW\",\"role\":\"admin\"}"; expect 201 "separate approver created"
http POST /v1/auth/login "" "{\"email\":\"$APEMAIL\",\"password\":\"$APPW\"}"; expect 200 "separate approver login"
APPROVER=$(echo "$BODY" | py "d['token']")

http POST /v1/workers "$ADMIN" "{\"name\":\"demo-worker-$(openssl rand -hex 3)\",\"backend_type\":\"local\"}"; expect 201 "worker created (token shown once)"
WID=$(echo "$BODY" | py "d['id']"); WTOK=$(echo "$BODY" | py "d['token']")
CLAIM='{"worker_api_version":"v1","capabilities":{"cuda_available":false,"gpu_count":0},"wait_ms":0}'
http POST /v1/worker/claim "lw_$(openssl rand -hex 32)" "$CLAIM"; expect 401 "unknown worker token rejected"
http POST /v1/worker/claim "$ADMIN" "$CLAIM"; expect 401 "user JWT rejected on worker route"
http GET /v1/projects "$WTOK"; expect 401 "worker token rejected on user route"

uv run --project worker-runtime python - "$W/data.safetensors" <<'PY'
import sys
import numpy as np
from safetensors.numpy import save_file
r = np.random.default_rng(7)  # synthetic, generated at demo time (SEC-DATA-12)
x = np.vstack([r.normal(-2, 1, (100, 4)), r.normal(2, 1, (100, 4))]).astype(np.float32)
save_file({
    "X": x,
    "y": np.array([0] * 100 + [1] * 100, dtype=np.int64),
    "ids": np.arange(7000000, 7000200, dtype=np.int64),
}, sys.argv[1])
PY
LOCAL_SHA=$(sha256sum "$W/data.safetensors" | cut -d' ' -f1)

http POST /v1/projects "$OP" '{"name":"demo"}'; expect 201 "project"; PROJ=$(echo "$BODY" | py "d['id']")
http POST /v1/datasets "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"toy\"}"; expect 201 "dataset"; DS=$(echo "$BODY" | py "d['id']")
http POST "/v1/datasets/$DS/versions" "$OP" "@$W/data.safetensors"; expect 201 "dataset version uploaded (streamed)"
DSV=$(echo "$BODY" | py "d['id']"); [ "$(echo "$BODY" | py "d['checksum']")" = "$LOCAL_SHA" ] || fail "server checksum != local sha256"; ok "dataset checksum verified via API metadata"
http POST /v1/models "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"clf\"}"; expect 201 "model"; MODEL=$(echo "$BODY" | py "d['id']")

EXP="{\"project_id\":\"$PROJ\",\"model_id\":\"$MODEL\",\"dataset_version_id\":\"$DSV\"}"
http POST /v1/experiments "$OP" "$EXP"; expect 202 "train job submitted"; JOB=$(echo "$BODY" | py "d['job_id']")
http POST /v1/experiments "$OP" "$EXP"; expect 429 "admission limit (dev=1) → 429, not queued"
http GET "/v1/jobs/$JOB" "$OP"; [ "$(echo "$BODY" | py "d['status']")" = queued ] || fail "job should be queued before a worker runs"; ok "state queued"

printf 'LETHE_WORKER_TOKEN=%s\n' "$WTOK" > "$W/.env.worker"; chmod 600 "$W/.env.worker"
PY=$(uv run --project worker-runtime python -c 'import sys; print(sys.executable)')
( set -a; . "$W/.env.worker"; set +a
  LETHE_API_URL="$API" LETHE_INSECURE_LOCAL=1 LETHE_WORKDIR="$W/work" \
  exec setsid "$PY" -m lethe_worker >"$W/worker.log" 2>&1 ) & demo_process_track "$!" worker
SEEN=queued; STATUS=queued
for _ in $(seq 1 120); do
  http GET "/v1/jobs/$JOB" "$OP"; STATUS=$(echo "$BODY" | py "d['status']")
  case " $SEEN " in *" $STATUS "*) ;; *) SEEN="$SEEN $STATUS";; esac
  [ "$STATUS" = succeeded ] || [ "$STATUS" = failed ] && break; sleep 0.5
done
[ "$STATUS" = succeeded ] || { tail -5 "$W/worker.log" >&2; fail "job ended $STATUS"; }
ok "job states observed: $SEEN"
echo "$BODY" | py "d['metrics']['train_accuracy'] > 0.9" | grep -q True || fail "train_accuracy too low"; ok "metrics recorded (train_accuracy > 0.9)"

http GET "/v1/models/$MODEL/versions" "$OP"; expect 200 "model versions"
echo "$BODY" | py "len(d['items'])==1 and d['items'][0]['status']=='ready' and len(d['items'][0]['checksum'])==64" | grep -q True || fail "expected one ready version with sha256 checksum"
ok "model version ready with checksum"
for p in "/v1/jobs/$JOB" "/v1/models/$MODEL/versions" "/v1/dataset-versions/$DSV" "/v1/jobs"; do
  http GET "$p" "$OP"; echo "$BODY" | grep -qE 'safetensors|datasets/|models/|checkpoints/|job_spec|lease_owner|"uri"' && fail "response leaks storage/internal data: $p"; done
ok "no storage URIs or job payloads in any response"

SID=""; for _ in $(seq 1 30); do
  http GET /v1/strategies "$ADMIN"; SID=$(echo "$BODY" | py "next((i['id'] for i in d['items'] if i['name']=='sisa' and i['version']=='$SISA_VERSION'),'')")
  [ -n "$SID" ] && break; sleep 1; done
[ -n "$SID" ] || fail "worker did not register the sisa strategy"; ok "worker registered sisa from its installed plugin"
[ "$(echo "$BODY" | py "[i['enabled'] for i in d['items'] if i['name']=='sisa' and i['version']=='$SISA_VERSION'][0]")" = "False" ] || fail "new strategy must register disabled"; ok "strategy registered disabled"
http POST /v1/worker/strategies "$WTOK" "{\"manifests\":[{\"name\":\"sisa\",\"version\":\"$SISA_VERSION\",\"api_version\":\"v1\",\"min_hardware\":\"cpu\",\"exact_unlearning\":true,\"supported_metrics\":[\"forget_acc\"],\"max_state_bytes\":1048576,\"max_runtime_ms\":600000,\"job_spec_schema\":{\"type\":\"object\"}}]}"; expect 409 "changed manifest rejected"
http POST "/v1/strategies/$SID/enable" "$OP" '{}'; expect 403 "operator cannot enable strategy"
http POST "/v1/strategies/$SID/enable" "$ADMIN" '{}'; expect 200 "admin enabled strategy"
EXPS="{\"project_id\":\"$PROJ\",\"model_id\":\"$MODEL\",\"dataset_version_id\":\"$DSV\",\"backend_type\":\"local\",\"strategy_id\":\"$SID\",\"params\":{\"seed\":3,\"max_iter\":100,\"shards\":4}}"
http POST /v1/experiments "$OP" "$EXPS"; expect 202 "SISA job submitted"; SJOB=$(echo "$BODY" | py "d['job_id']")
ST=""; for _ in $(seq 1 90); do http GET "/v1/jobs/$SJOB" "$OP"; ST=$(echo "$BODY" | py "d['status']"); [ "$ST" = succeeded ] && break; [ "$ST" = failed ] && fail "SISA job failed: $BODY"; sleep 1; done
[ "$ST" = succeeded ] || fail "SISA job did not finish: $ST"; ok "SISA job succeeded"
echo "$BODY" | py "d['metrics']['shards'] == 4" | grep -q True || fail "SISA metrics missing"; [ "$(echo "$BODY" | py "d['has_checkpoint']")" = "True" ] || fail "per-shard checkpoints were not recorded"; ok "SISA metrics + checkpoints recorded"

http GET "/v1/models/$MODEL/versions" "$OP"; expect 200 "versions before promotion"
V0=$(echo "$BODY" | py "next((i['id'] for i in d['items'] if i['status']=='ready' and i.get('path_taken')=='train'),'')")
[ -n "$V0" ] || fail "baseline (plain train) version missing"
http POST "/v1/model-versions/$V0/promote" "$ADMIN" '{}'; expect 204 "baseline promoted (becomes the rollback target)"
http GET "/v1/models/$MODEL/versions" "$OP"; expect 200 "SISA model version listed"
SISA_MV=$(echo "$BODY" | py "next((i['id'] for i in d['items'] if i['status']=='ready' and i.get('path_taken')=='sisa_train'),'')")
[ -n "$SISA_MV" ] || fail "ready SISA model version missing"
http POST "/v1/model-versions/$SISA_MV/promote" "$ADMIN" '{}'; expect 204 "SISA base promoted by separate admin"
http GET "/v1/models/$MODEL" "$OP"; expect 200 "model head readable"
[ "$(echo "$BODY" | py "d['current_version_id']")" = "$SISA_MV" ] || fail "promoted SISA version is not current"

# ---- drift: a same-distribution batch must NOT create a repair; a shifted batch must ----
uv run --project worker-runtime python - "$W/same.safetensors" "$W/shift.safetensors" <<'PY'
import sys
import numpy as np
from safetensors.numpy import save_file
r = np.random.default_rng(11)  # synthetic, generated at demo time (SEC-DATA-12)
same = np.vstack([r.normal(-2, 1, (100, 4)), r.normal(2, 1, (100, 4))]).astype(np.float32)
shift = (same + 5.0).astype(np.float32)
save_file({"X": same}, sys.argv[1])
save_file({"X": shift}, sys.argv[2])
PY
wait_job() { local j=$1 s=""; for _ in $(seq 1 90); do http GET "/v1/jobs/$j" "$OP"; s=$(echo "$BODY" | py "d['status']"); [ "$s" = succeeded ] && return 0; [ "$s" = failed ] && fail "job $j failed: $BODY"; sleep 1; done; fail "job $j did not finish ($s)"; }
DQ="project_id=$PROJ&model_id=$MODEL"
http POST "/v1/drift-events?$DQ&alpha=1" "$OP" "@$W/same.safetensors"; expect 400 "alpha outside policy bounds rejected"
http POST "/v1/drift-events?$DQ" "$OP" '{}'; expect 415 "non-octet-stream upload rejected"
http POST "/v1/drift-events?$DQ" "" "@$W/same.safetensors"; expect 401 "unauthenticated drift upload rejected"
http POST "/v1/drift-events?$DQ" "$OP" "@$W/same.safetensors"; expect 202 "same-distribution batch accepted"
DJ1=$(echo "$BODY" | py "d['job_id']"); wait_job "$DJ1"
echo "$BODY" | py "d['metrics']['drift_p_value'] > 0.01 and d['metrics']['drift_score'] < 0.2" | grep -q True || fail "same-distribution batch looked drifted: $BODY"
ok "no drift detected on a same-distribution batch"
http GET "/v1/repair-requests?limit=200" "$OP"; expect 200 "repairs listed"
echo "$BODY" | py "not any(i['type']=='drift' and i['target_model_id']=='$MODEL' for i in d['items'])" | grep -q True || fail "a drift repair was created without drift"
ok "no drift repair created without drift"

http POST "/v1/drift-events?$DQ" "$OP" "@$W/shift.safetensors"; expect 202 "shifted batch accepted"
DJ2=$(echo "$BODY" | py "d['job_id']"); wait_job "$DJ2"
echo "$BODY" | py "d['metrics']['drift_p_value'] < 0.01 and d['metrics']['drift_score'] > 0.5" | grep -q True || fail "shifted batch not detected: $BODY"
ok "drift detected (KS) on the shifted batch"
http GET "/v1/repair-requests?limit=200" "$OP"; expect 200 "repairs listed after drift"
DREP=$(echo "$BODY" | py "next((i['id'] for i in d['items'] if i['type']=='drift' and i['target_model_id']=='$MODEL'),'')")
[ -n "$DREP" ] || fail "drift did not auto-create a repair"
http GET "/v1/repair-requests/$DREP" "$OP"; expect 200 "drift repair readable"
echo "$BODY" | py "d['status']=='pending_approval' and d['type']=='drift'" | grep -q True || fail "drift repair not pending approval: $BODY"
ok "drift auto-created a system-requested repair in pending_approval"
http POST "/v1/repair-requests/$DREP/approve" "$OP" '{}'; expect 403 "operator cannot approve the drift repair"
http POST "/v1/drift-events?$DQ" "$OP" "@$W/shift.safetensors"; expect 202 "re-upload of the same batch is idempotent (one job)"
[ "$(echo "$BODY" | py "d['job_id']")" = "$DJ2" ] || fail "duplicate drift upload created a second job"; ok "duplicate batch collapsed to one job"
http POST "/v1/repair-requests/$DREP/approve" "$APPROVER" '{}'; expect 204 "drift repair approved by a human admin"
http GET "/v1/models/$MODEL" "$OP"; expect 200 "model head after drift repair"
[ "$(echo "$BODY" | py "d['current_version_id']")" = "$V0" ] || fail "drift repair did not roll back to the baseline"
ok "approved drift repair rolled the model back to the baseline version"

# ---- external-hardware strategies are refused on a CPU-only pool ----
FRID=""; for _ in $(seq 1 30); do
  http GET /v1/strategies "$ADMIN"; FRID=$(echo "$BODY" | py "next((i['id'] for i in d['items'] if i['name']=='full_retrain'),'')")
  [ -n "$FRID" ] && break; sleep 1; done
[ -n "$FRID" ] || fail "worker did not register the full_retrain stub"; ok "full_retrain registered (disabled)"
http POST "/v1/strategies/$FRID/enable" "$ADMIN" '{}'; expect 200 "admin enabled full_retrain"
EXPF="{\"project_id\":\"$PROJ\",\"model_id\":\"$MODEL\",\"dataset_version_id\":\"$DSV\",\"backend_type\":\"local\",\"strategy_id\":\"$FRID\",\"params\":{\"seed\":3,\"max_iter\":100,\"shards\":4}}"
http POST /v1/experiments "$OP" "$EXPF"; expect 422 "full_retrain refused on a CPU-only pool"
echo "$BODY" | grep -qi "external hardware required" || fail "refusal does not say external hardware is required: $BODY"
ok "refusal names the missing capability: external hardware required"
GRID=""; http GET /v1/strategies "$ADMIN"; GRID=$(echo "$BODY" | py "next((i['id'] for i in d['items'] if i['name']=='gradient_reversal'),'')")
if [ -n "$GRID" ]; then
  http POST "/v1/strategies/$GRID/enable" "$ADMIN" '{}'; expect 200 "admin enabled gradient_reversal stub"
  http POST /v1/experiments "$OP" "${EXPF/$FRID/$GRID}"
  { [ "$CODE" = 400 ] || [ "$CODE" = 422 ]; } || fail "stub accepted a train job: $CODE $BODY"; ok "stub strategy cannot receive a train job → $CODE"
fi

# ---- loopback-only metrics ----
MURL="http://127.0.0.1:${LETHE_PHASE3_METRICS_PORT:-19093}/metrics"
MET=$(curl -sf "$MURL") || fail "metrics listener not reachable on loopback"
echo "$MET" | grep -q 'lethe_jobs{type="drift_check",status="succeeded"}' || fail "metrics missing drift_check jobs"
echo "$MET" | grep -q 'lethe_drift_events{triggered="true"}' || fail "metrics missing triggered drift events"
echo "$MET" | grep -qiE '[0-9a-f]{8}-[0-9a-f]{4}-|@|token|safetensors' && fail "metrics leak identifiers"
ok "metrics served on loopback with enum labels only"
http GET /metrics; [ "$CODE" = 404 ] || fail "/metrics must not exist on the public listener (got $CODE)"; ok "public listener has no /metrics"
RC=0; LETHE_METRICS_ADDR="0.0.0.0:19099" LETHE_LISTEN_ADDR="127.0.0.1:0" timeout 10 "$BIN" serve >/dev/null 2>&1 || RC=$?
{ [ "$RC" != 0 ] && [ "$RC" != 124 ]; } || fail "server booted with a non-loopback metrics address (rc=$RC)"; ok "non-loopback metrics address refused at boot"

http GET "/v1/audit-logs?limit=200" "$OP"; expect 200 "audit log readable"
for a in drift_submit drift_detected repair_create repair_approve rollback_applied; do
  echo "$BODY" | py "'$a' in [i['action'] for i in d['items']]" | grep -q True || fail "audit missing $a"; done
ok "drift audit trail complete"
grep -q "$WTOK\|$OPPW\|$APPW\|$LETHE_BOOTSTRAP_ADMIN_PASSWORD" "$W/server.log" "$W/worker.log" && fail "secret found in logs"; ok "no secrets in server/worker logs"
echo "PHASE 3 DEMO PASSED"
