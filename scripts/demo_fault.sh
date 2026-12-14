#!/usr/bin/env bash
# Fault demo (real server + real workers, public API only; ported to the evidence-first API, ADR-0014):
# worker A is killed with `kill -9` mid-job → the job goes stale → is requeued → a DIFFERENT worker (B, separate token
# and workdir) resumes from A's last checkpoint → exactly one model version; A's late calls are rejected (409).
DEMO_NAME=fault DEMO_PORT=18081 DEMO_START_WORKER=0
export LETHE_ADMISSION_LIMIT=1 LETHE_STALE_AFTER_S=6 LETHE_SWEEP_INTERVAL_S=1   # short windows; production defaults are 90 s / 15 s
source "$(dirname "$0")/demo_lib.sh"
trap 'demo_process_stop_current' EXIT
wait_poll() { local n=$1; shift; for _ in $(seq 1 "$n"); do "$@" && return 0; sleep 1; done; return 1; }

WTOK_A=$WTOK
http POST /v1/workers "$ADMIN" "{\"name\":\"fault-b-$(openssl rand -hex 3)\",\"backend_type\":\"local\"}"; expect 201 "worker B created"
WTOK_B=$(echo "$BODY" | py "d['token']")
start_proc() { # token workdir log → WPID (own session so SIGKILL hits exactly one worker)
  ( export LETHE_WORKER_TOKEN="$1" LETHE_API_URL="$API" LETHE_INSECURE_LOCAL=1 LETHE_WORKDIR="$2"; exec setsid "$PYBIN" -m lethe_worker >"$3" 2>&1 ) &
  WPID=$!; demo_process_track "$WPID" worker
}

uv run --project worker-runtime python scripts/generate_synthetic.py "$W/clean.parquet" --manifest "$W/clean.json" --seed 7 --rows 600 --poison-fraction 0
http POST /v1/projects "$OP" '{"name":"fault"}'; expect 201 project; PROJ=$(echo "$BODY" | py "d['id']")
http POST /v1/datasets "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"toy\"}"; expect 201 dataset; DS=$(echo "$BODY" | py "d['id']")
start_proc "$WTOK_A" "$W/work-a" "$W/worker-a.log"; WPID_A=$WPID   # a worker must be up to validate the upload
http POST "/v1/datasets/$DS/versions" "$OP" "@$W/clean.parquet"; expect 201 "dataset uploaded"; DSV=$(echo "$BODY" | py "d['id']")
wait_for "dataset validation valid" 120 "/v1/dataset-versions/$DSV" "$OP" "d['validation_status']=='valid'"
make_model "$PROJ" fault-sisa logreg_softmax sisa; MODEL=$MODEL_ID
http GET /v1/strategies "$ADMIN"; SID=$(echo "$BODY" | py "next(i['id'] for i in d['items'] if i['name']=='sisa' and i['enabled'])")

# 8 shards × 1.5 s pacing ≈ 12 s of work, checkpointed after every shard
PARAMS=$(params_for logreg_softmax '{"seed":3,"max_iter":100,"shards":8,"shard_delay_ms":1500}')
http POST /v1/experiments "$OP" "{\"project_id\":\"$PROJ\",\"model_id\":\"$MODEL\",\"dataset_version_id\":\"$DSV\",\"backend_type\":\"local\",\"template_name\":\"logreg_softmax\",\"template_version\":\"1\",\"training_mode\":\"sisa\",\"strategy_id\":\"$SID\",\"params\":$PARAMS}" -H 'Idempotency-Key: fault-sisa-1'
expect 202 "SISA job submitted"; JOB=$(echo "$BODY" | py "d['job_id']")
has_cp() { http GET "/v1/jobs/$JOB" "$OP"; [ "$(echo "$BODY" | py "d['status']+'/'+str(d['has_checkpoint'])")" = "running/True" ]; }
wait_poll 90 has_cp || fail "worker A never reported a checkpoint: $BODY"; ok "worker A running with a reported checkpoint"

kill -9 "$WPID_A"; ok "worker A killed with SIGKILL mid-job"
start_proc "$WTOK_B" "$W/work-b" "$W/worker-b.log"
done_job() { http GET "/v1/jobs/$JOB" "$OP"; s=$(echo "$BODY" | py "d['status']"); [ "$s" != failed ] || fail "job failed after takeover: $BODY"; [ "$s" = succeeded ]; }
wait_poll 120 done_job || fail "worker B did not finish the job (status: $(echo "$BODY" | py "d['status']"))"; ok "job succeeded after takeover"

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
! grep -qF -e "$WTOK_A" -e "$WTOK_B" -e "$LETHE_BOOTSTRAP_ADMIN_PASSWORD" "$W/server.log" "$W/worker-a.log" "$W/worker-b.log" || fail "secret found in logs"; ok "no secrets in logs"
echo "FAULT DEMO PASSED"
