#!/usr/bin/env bash
# Evidence-first MVP exit demo (spec_upgrade §10 E1–E3): public API only, real server + real worker, synthetic Parquet.
# upload → validation → train → baseline → promote → backdoor forget → pre-check → candidate → evidence →
# self-approval refused → different admin approves → promotion → audit; sample-ID canary absent from logs.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/demo_processes.sh
[ -f .env ] && { set -a; . ./.env; set +a; }
: "${DATABASE_URL:?}" "${MIGRATOR_DATABASE_URL:?}" "${JWT_SIGNING_KEY:?}" "${LETHE_BOOTSTRAP_ADMIN_PASSWORD:?}" "${LETHE_JWT_AUDIENCE:?}"
PORT="${LETHE_DEMO_PORT:-18082}"; API="http://127.0.0.1:$PORT"
demo_process_begin evidence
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
http POST /v1/workers "$ADMIN" "{\"name\":\"evidence-$(openssl rand -hex 3)\",\"backend_type\":\"local\"}"; expect 201 "worker created"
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
( set -a; . "$W/.env.worker"; set +a
  LETHE_API_URL="$API" LETHE_INSECURE_LOCAL=1 LETHE_WORKDIR="$W/work" exec setsid "$PYBIN" -m lethe_worker >"$W/worker.log" 2>&1 ) & demo_process_track "$!" worker

# Generate the in-distribution S1 fixture at test time. It provides several hundred
# eligible holdout probes for the frozen five-point ASR tolerance.
PYTHONPATH=demo-assets/lethe-demo-assets-v2/tools uv run --project worker-runtime python - "$W/poison.parquet" "$W/ids.txt" "$W/probe.json" <<'PY'
import json, pathlib, sys
import numpy as np
import generate_demo_assets as G
d = G.make("blobs_backdoor", G.SEED)
G.write_parquet(pathlib.Path(sys.argv[1]), d["ids"], d["y"], d["split"], d["X"], np.random.default_rng(G.SEED + 1))
pathlib.Path(sys.argv[2]).write_text("\n".join(d["ids"][i] for i in np.flatnonzero(d["bd"])) + "\n")
b = d["cfg"]["bd"]
pathlib.Path(sys.argv[3]).write_text(json.dumps({"feature_indices": b["idx"], "values": b["vals"], "target_class": b["target"]}))
PY
chmod 600 "$W/ids.txt"; CANARY=$(head -1 "$W/ids.txt")

http POST /v1/projects "$OP" '{"name":"evidence-demo"}'; expect 201 project; PROJ=$(echo "$BODY" | py "d['id']")
http GET /v1/model-templates "$OP"; expect 200 "template catalogue"
TPL=$(echo "$BODY" | py "[t for t in d['templates'] if t['name']=='logreg_softmax'][0]['version']")
http POST /v1/models "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"clf\",\"template_name\":\"logreg_softmax\",\"template_version\":\"$TPL\",\"training_mode\":\"standard\"}"; expect 201 model
MODEL=$(echo "$BODY" | py "d['id']")
http POST /v1/datasets "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"poisoned\"}"; expect 201 dataset; DS=$(echo "$BODY" | py "d['id']")
http POST "/v1/datasets/$DS/versions" "$OP" "@$W/poison.parquet"; expect 201 "parquet uploaded (streamed)"; DSV=$(echo "$BODY" | py "d['id']")
wait_for "dataset validation valid (server-derived)" 120 "/v1/dataset-versions/$DSV" "$OP" "d['validation_status']=='valid'"

http GET /v1/model-templates "$OP"
PARAMS=$(echo "$BODY" | python3 -c "import sys,json; d=json.load(sys.stdin); t=[t for t in d['templates'] if t['name']=='logreg_softmax'][0]; p={k:(r.get('default', (r.get('enum') or [''])[0])) for k,r in t['parameter_schema'].items()}; p.update(epochs=40,batch_size=128,learning_rate=0.05,l2=0.0001,seed=20261124,max_iter=100,shard_delay_ms=0,shards=0); print(json.dumps(p))")
http POST /v1/experiments "$OP" "{\"project_id\":\"$PROJ\",\"model_id\":\"$MODEL\",\"dataset_version_id\":\"$DSV\",\"backend_type\":\"local\",\"template_name\":\"logreg_softmax\",\"template_version\":\"$TPL\",\"training_mode\":\"standard\",\"params\":$PARAMS}" -H 'Idempotency-Key: ev-train-1'
expect 202 "train submitted"; JOB=$(echo "$BODY" | py "d['job_id']")
wait_for "train job succeeded" 300 "/v1/jobs/$JOB" "$OP" "d['status']=='succeeded'"
wait_for "model version ready" 60 "/v1/models/$MODEL/versions" "$OP" "any(v['status']=='ready' for v in d['items'])"
VER=$(echo "$BODY" | py "[v['id'] for v in d['items'] if v['status']=='ready'][0]")
wait_for "baseline evaluation recorded" 300 "/v1/model-versions/$VER/evaluations" "$OP" "any(e['evaluation_kind']=='baseline' and e['status']=='succeeded' for e in d['items'])"
http POST "/v1/model-versions/$VER/promote" "$ADA"; [ "$CODE" = 200 ] || [ "$CODE" = 204 ] || fail "promote: $CODE $BODY"; ok "initial version promoted (baseline evidence present)"

# Gaussian naive Bayes (ADR-0013): a second template is selectable and only the compatible strategy is eligible.
http POST /v1/models "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"nb\",\"template_name\":\"gaussian_nb\",\"template_version\":\"1\",\"training_mode\":\"standard\"}"; expect 201 "gaussian_nb model created"
NBMODEL=$(echo "$BODY" | py "d['id']")
http GET /v1/model-templates "$OP"
NBPARAMS=$(echo "$BODY" | python3 -c "import sys,json; d=json.load(sys.stdin); t=[t for t in d['templates'] if t['name']=='gaussian_nb'][0]; p={k:(r.get('default', (r.get('enum') or [''])[0])) for k,r in t['parameter_schema'].items()}; p.update(max_iter=100, shard_delay_ms=0, shards=0); print(json.dumps(p))")
http POST /v1/experiments "$OP" "{\"project_id\":\"$PROJ\",\"model_id\":\"$NBMODEL\",\"dataset_version_id\":\"$DSV\",\"backend_type\":\"local\",\"template_name\":\"gaussian_nb\",\"template_version\":\"1\",\"training_mode\":\"standard\",\"params\":$NBPARAMS}" -H 'Idempotency-Key: ev-train-nb'
expect 202 "gaussian_nb train submitted"; NBJOB=$(echo "$BODY" | py "d['job_id']")
wait_for "gaussian_nb train succeeded" 300 "/v1/jobs/$NBJOB" "$OP" "d['status']=='succeeded'"
wait_for "gaussian_nb version ready" 60 "/v1/models/$NBMODEL/versions" "$OP" "any(v['status']=='ready' for v in d['items'])"
NBVER=$(echo "$BODY" | py "[v['id'] for v in d['items'] if v['status']=='ready'][0]")
wait_for "gaussian_nb baseline recorded" 300 "/v1/model-versions/$NBVER/evaluations" "$OP" "any(e['evaluation_kind']=='baseline' and e['status']=='succeeded' for e in d['items'])"
http POST "/v1/model-versions/$NBVER/promote" "$ADA"; [ "$CODE" = 200 ] || [ "$CODE" = 204 ] || fail "gaussian_nb promote: $CODE $BODY"; ok "gaussian_nb model promoted"
http GET "/v1/model-versions/$NBVER/eligible-strategies?required_guarantee=any" "$OP"; expect 200 "gaussian_nb eligible strategies"
[ "$(echo "$BODY" | py "{i['name']:(i['eligible'], i['reason']) for i in d['items'] if i['name'] in ('nb_decrement','gradient_reversal','fisher_diag','sisa')} == {'nb_decrement': (True, ''), 'gradient_reversal': (False, 'template_incompatible'), 'fisher_diag': (False, 'template_incompatible'), 'sisa': (False, 'template_incompatible')}")" = True ] || fail "gaussian_nb eligibility is wrong: $(echo "$BODY" | py "[(i['name'], i['eligible'], i['reason']) for i in d['items']]")"
[ "$(echo "$BODY" | py "[i['stored_guarantee'] for i in d['items'] if i['name']=='nb_decrement'][0]")" = approximate ] || fail "nb_decrement is never exact before evidence"
[ "$(echo "$BODY" | py "[i['guarantee_basis'] for i in d['items'] if i['name']=='nb_decrement'][0]")" = reference_evidence ] || fail "nb_decrement guarantee basis must be reference_evidence (ADR-0014)"
NBSTRAT=$(echo "$BODY" | py "[i['id'] for i in d['items'] if i['name']=='nb_decrement'][0]")
ok "gaussian_nb: only nb_decrement eligible; approximate until the reference retrain measures equivalence"
http GET "/v1/model-versions/$NBVER/eligible-strategies?required_guarantee=exact" "$OP"; expect 200 "gaussian_nb eligibility for required_guarantee=exact"
echo "$BODY" | py "[i['reason'] for i in d['items'] if i['name']=='nb_decrement'][0]" | grep -qx guarantee_unmet || fail "an approximate path must not satisfy required_guarantee=exact"
ok "required_guarantee=exact is never satisfied by nb_decrement"
http GET "/v1/model-versions/$VER/eligible-strategies?required_guarantee=any" "$OP"
echo "$BODY" | py "[i['reason'] for i in d['items'] if i['name']=='nb_decrement'][0]" | grep -qx template_incompatible || fail "nb_decrement must be ineligible for logreg models"
ok "nb_decrement ineligible for logreg models"

# Execute the NB strategy through the real worker, then reject its candidate so the shared dataset head stays put
# for the logreg approval scenario below.
python3 - "$W/ids.txt" "$W/nb-forget.json" "$PROJ" "$NBMODEL" "$NBSTRAT" <<'PY'
import json, pathlib, sys
ids = [line.strip() for line in pathlib.Path(sys.argv[1]).read_text().splitlines() if line.strip()]
request = {"type": "forget", "project_id": sys.argv[3], "model_id": sys.argv[4], "ids": ids,
           "justification_category": "data_subject_request", "required_guarantee": "any",
           "backend_type": "local", "strategy_id": sys.argv[5]}
pathlib.Path(sys.argv[2]).write_text(json.dumps(request, separators=(",", ":")))
PY
chmod 600 "$W/nb-forget.json"
http POST /v1/repair-requests "$ADA" "@$W/nb-forget.json" -H 'Idempotency-Key: ev-forget-nb'; expect 202 "gaussian_nb forget accepted"
NBRID=$(echo "$BODY" | py "d['id']")
wait_for "nb_decrement reaches pending_approval" 300 "/v1/repair-requests/$NBRID" "$ADA" "d['status']=='pending_approval'"
[ "$(echo "$BODY" | py "d['path_taken']=='nb_decrement' and d['guarantee']=='exact' and bool(d['candidate_model_version_id'])")" = True ] || fail "nb_decrement candidate must be exact after measured equivalence (ADR-0014): $(echo "$BODY" | py "(d['path_taken'], d['guarantee'])")"
ok "nb_decrement executed by the worker; guarantee established as exact by measured equivalence to the reference retrain"
http GET "/v1/repair-requests/$NBRID/evidence" "$ADA"; expect 200 "nb evidence report"
echo "$BODY" | py "d['candidate']['guarantee']=='exact' and 'approximate_guarantee' not in d['residual_risk'] and d['reference']['status']=='available'" | grep -q True || fail "nb evidence must show exact with an available reference"
ok "nb evidence: exact, reference available, no approximate_guarantee risk"
http POST "/v1/repair-requests/$NBRID/reject" "$ADB" '{}'; expect 204 "gaussian_nb candidate rejected without moving dataset head"

# GPU-only strategies are visible but never eligible/queued.
http GET "/v1/model-versions/$VER/eligible-strategies?required_guarantee=any" "$OP"; expect 200 "eligible strategies"
[ "$(echo "$BODY" | py "any(i['reason']=='requires_gpu' and not i['eligible'] for i in d['items'])")" = True ] || fail "GPU strategies must report requires_gpu"; ok "fine_tune/full_retrain report requires_gpu"

# Backdoor forget requested by admin A (so admin A's approval attempt is a real SoD violation).
FORGET=$(python3 - "$W/ids.txt" "$W/probe.json" "$PROJ" "$MODEL" <<'PY'
import json, sys
ids = [l.strip() for l in open(sys.argv[1]) if l.strip()]
print(json.dumps({"type": "forget", "project_id": sys.argv[3], "model_id": sys.argv[4], "ids": ids, "justification_category": "backdoor",
  "backdoor_probe": json.load(open(sys.argv[2])), "required_guarantee": "any", "backend_type": "local"}))
PY
)
http POST /v1/repair-requests "$ADA" "$FORGET" -H 'Idempotency-Key: ev-forget-1'; expect 202 "forget request accepted"
RID=$(echo "$BODY" | py "d['id']")
wait_for "repair reaches pending_approval" 900 "/v1/repair-requests/$RID" "$ADA" "d['status']=='pending_approval'"
CAND=$(echo "$BODY" | py "d['candidate_model_version_id']")
http GET "/v1/repair-requests/$RID/evidence" "$OP"; expect 200 "evidence report"
[ "$(echo "$BODY" | py "d['profile'].get('reference_seeds', 1)")" = "${LETHE_REFERENCE_SEEDS:-1}" ] || fail "evidence profile did not freeze the configured reference seed count"
VALIDITY_CONFIG=configs/demo-evidence-validity.json
[ "$(echo "$BODY" | python3 -c 'import json,sys; d=json.load(sys.stdin); c=json.load(open(sys.argv[1])); m=d["influence_precheck"]["metrics"]; print(d["influence_precheck"]["outcome"]=="influence_detected" and m["base.probe.asr"]>=c["min_base_asr"] and m["ref.probe.asr"]<=c["max_reference_asr"] and m["influence.probe.asr_delta.ci_low"]>c["min_paired_base_reference_ci_low"] and m["influence.probe.asr_delta.n"]>=c["min_eligible_probes"])' "$VALIDITY_CONFIG")" = True ] || fail "S1 fixture failed frozen attribution thresholds"
[ "$(echo "$BODY" | py "next(r['state'] for r in d['rules'] if r['id']=='attack_success_rate') != 'unavailable' and d['quality']['asr_change']['point'] < 0")" = True ] || fail "candidate ASR did not move directionally on an attributed probe"
[ "$(echo "$BODY" | py "'source data not purged' in d['statement'] and bool(d['reference']['status'])")" = True ] || fail "evidence report incomplete"
for bad in erased compliant "$CANARY"; do echo "$BODY" | grep -qi -- "$bad" && fail "evidence contains forbidden text"; done; ok "evidence allowlisted, wording and ID-canary clean"

http GET "/v1/repair-requests/$RID/evidence/snapshot" "$OP"; expect 404 "no evidence snapshot before approval"
http POST "/v1/repair-requests/$RID/approve" "$ADA" '{}'
case "$CODE" in 403|409) ok "self-approval refused → $CODE";; *) fail "self-approval must be refused, got $CODE";; esac
http POST "/v1/repair-requests/$RID/approve" "$ADB" '{}'; expect 204 "different admin approved"
http GET "/v1/models/$MODEL" "$OP"; [ "$(echo "$BODY" | py "d['current_version_id']")" = "$CAND" ] || fail "candidate not current"; ok "candidate atomically promoted"
http GET "/v1/repair-requests/$RID/evidence/snapshot" "$OP"; expect 200 "evidence snapshot frozen at approval"
SNAPSHA=$(echo "$BODY" | py "d['sha256']")
[ "$(echo "$BODY" | py "len(d['sha256'])==64 and d['snapshot']['snapshot']['version']=='1' and d['snapshot']['repair']['status']=='completed' and 'source data not purged' in d['snapshot']['statement']")" = True ] || fail "snapshot content invalid"
for bad in erased compliant "$CANARY"; do echo "$BODY" | grep -qi -- "$bad" && fail "snapshot contains forbidden text"; done; ok "snapshot allowlisted, wording and ID-canary clean"
http POST "/v1/repair-requests/$RID/approve" "$ADB" '{}'; [ "$CODE" = 409 ] || fail "replayed approve must be 409, got $CODE"; ok "replayed approve → 409"

# S5 (spec §12): a separate clean model supplies enough train rows for a narrow
# confidence interval. The 600-row poisoned fixture cannot satisfy the frozen
# MIA margin at 95% confidence even when its clean rows show no detectable effect.
uv run --project worker-runtime python scripts/generate_synthetic.py "$W/clean.parquet" --manifest "$W/clean.json" --seed 11 --rows 10000 --poison-fraction 0
http POST /v1/models "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"clean-clf\",\"template_name\":\"logreg_softmax\",\"template_version\":\"$TPL\",\"training_mode\":\"standard\"}"; expect 201 "clean model"; CLEAN_MODEL=$(echo "$BODY" | py "d['id']")
http POST /v1/datasets "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"clean-data\"}"; expect 201 "clean dataset"; CLEAN_DS=$(echo "$BODY" | py "d['id']")
http POST "/v1/datasets/$CLEAN_DS/versions" "$OP" "@$W/clean.parquet"; expect 201 "clean parquet uploaded"; CLEAN_DSV=$(echo "$BODY" | py "d['id']")
wait_for "clean dataset validation valid" 120 "/v1/dataset-versions/$CLEAN_DSV" "$OP" "d['validation_status']=='valid'"
http POST /v1/experiments "$OP" "{\"project_id\":\"$PROJ\",\"model_id\":\"$CLEAN_MODEL\",\"dataset_version_id\":\"$CLEAN_DSV\",\"backend_type\":\"local\",\"template_name\":\"logreg_softmax\",\"template_version\":\"$TPL\",\"training_mode\":\"standard\",\"params\":$PARAMS}" -H 'Idempotency-Key: ev-clean-train-1'
expect 202 "clean train submitted"; CLEAN_JOB=$(echo "$BODY" | py "d['job_id']")
wait_for "clean train job succeeded" 300 "/v1/jobs/$CLEAN_JOB" "$OP" "d['status']=='succeeded'"
wait_for "clean model version ready" 60 "/v1/models/$CLEAN_MODEL/versions" "$OP" "any(v['status']=='ready' for v in d['items'])"
CLEAN_VER=$(echo "$BODY" | py "[v['id'] for v in d['items'] if v['status']=='ready'][0]")
wait_for "clean baseline recorded" 300 "/v1/model-versions/$CLEAN_VER/evaluations" "$OP" "any(e['evaluation_kind']=='baseline' and e['status']=='succeeded' for e in d['items'])"
http POST "/v1/model-versions/$CLEAN_VER/promote" "$ADA"; [ "$CODE" = 200 ] || [ "$CODE" = 204 ] || fail "clean promote: $CODE $BODY"; ok "clean model promoted"
uv run --project worker-runtime python - "$W/clean.json" "$W/clean-request.json" "$PROJ" "$CLEAN_MODEL" <<'PY'
import json, pathlib, sys
import numpy as np
m = json.loads(pathlib.Path(sys.argv[1]).read_text())
ids = np.random.default_rng(0).choice(m["train_clean_ids"], 6000, replace=False).tolist()
request = {"type": "forget", "project_id": sys.argv[3], "model_id": sys.argv[4], "ids": ids,
           "justification_category": "poisoned_data", "required_guarantee": "any", "backend_type": "local"}
pathlib.Path(sys.argv[2]).write_text(json.dumps(request, separators=(",", ":")))
PY
chmod 600 "$W/clean-request.json"
http POST /v1/repair-requests "$ADA" "@$W/clean-request.json" -H 'Idempotency-Key: ev-clean-1'
expect 202 "clean-ID forget accepted for pre-check"; CID=$(echo "$BODY" | py "d['id']")
wait_for "clean-ID repair settles" 900 "/v1/repair-requests/$CID" "$ADA" "d['status'] in ('infeasible','pending_approval','failed')"
echo "$BODY" | py "d['status']=='infeasible' and d['infeasible_code']=='no_detectable_influence'" | grep -q True \
  || fail "S5: clean IDs under poisoned_data must end infeasible/no_detectable_influence (got: $(echo "$BODY" | py "(d['status'], d['infeasible_code'])"))"
http GET "/v1/repair-requests/$CID/evidence" "$OP"; expect 200 "S5 evidence readable"
[ "$(echo "$BODY" | py "d['forget_set']['in_train'] == 6000")" = True ] || fail "S5 is vacuous: clean IDs must be in train"
ok "S5: unjustified statistical request → infeasible (no_detectable_influence), no strategy ran"

http GET "/v1/repair-requests/$RID/evidence/snapshot" "$OP"; [ "$(echo "$BODY" | py "d['sha256']")" = "$SNAPSHA" ] || fail "snapshot changed after replayed approval"; ok "snapshot immutable across replay"
http GET "/v1/audit-logs?limit=200" "$ADA"; expect 200 "audit log"
echo "$BODY" | grep -q "$SNAPSHA" || fail "forget_applied audit does not carry the snapshot digest"; ok "audit carries snapshot digest"
for a in dataset_validation_completed baseline_evaluation_completed influence_precheck_completed candidate_evaluation_completed guarantee_established repair_approve forget_applied; do
  echo "$BODY" | grep -q "$a" || fail "audit action missing: $a"; done; ok "audit trail complete"
grep -q -- "$CANARY" "$W/server.log" "$W/worker.log" && fail "sample-ID canary leaked into logs"; ok "sample-ID canary absent from server and worker logs"
echo "EVIDENCE DEMO PASS"
