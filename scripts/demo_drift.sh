#!/usr/bin/env bash
# Drift and regression routing demo (ADR-0015): public API only, real server + real worker, synthetic data.
# Shows that the platform recommends a rollback only when the evidence supports it, reviews otherwise, never
# duplicates an open proposal, lets a human admin decide, and can never turn a drift signal into a forget request.
DEMO_NAME=drift DEMO_PORT=18083
source "$(dirname "$0")/demo_lib.sh"
trap 'demo_process_stop_current' EXIT

uv run --project worker-runtime python scripts/generate_synthetic.py "$W/clean.parquet" --manifest "$W/clean.json" --seed 5 --rows 600 --poison-fraction 0
http POST /v1/projects "$OP" '{"name":"drift-demo"}'; expect 201 project; PROJ=$(echo "$BODY" | py "d['id']")
http POST /v1/datasets "$OP" "{\"project_id\":\"$PROJ\",\"name\":\"clean\"}"; expect 201 dataset; DS=$(echo "$BODY" | py "d['id']")
http POST "/v1/datasets/$DS/versions" "$OP" "@$W/clean.parquet"; expect 201 "parquet uploaded"; DSV=$(echo "$BODY" | py "d['id']")
wait_for "dataset validation valid" 120 "/v1/dataset-versions/$DSV" "$OP" "d['validation_status']=='valid'"

# Model A: two equally good versions (v2 current, v1 the safe rollback target).
make_model "$PROJ" model-a logreg_softmax standard; MA=$MODEL_ID
train_version "$PROJ" "$MA" "$DSV" logreg_softmax a-v1; A1=$VER; promote "$A1" "model A v1"
train_version "$PROJ" "$MA" "$DSV" logreg_softmax a-v2 '{"seed":8}'; A2=$VER; promote "$A2" "model A v2 (v1 is now superseded)"
# Model B: v2 is a deliberately untrained regression of a good v1. (A near-zero-step logistic model would NOT regress:
# the sign of w·x+b is scale-invariant. An MLP at random initialisation does.)
make_model "$PROJ" model-b mlp_small standard; MB=$MODEL_ID
train_version "$PROJ" "$MB" "$DSV" mlp_small b-v1; B1=$VER; promote "$B1" "model B v1"
train_version "$PROJ" "$MB" "$DSV" mlp_small b-v2 '{"epochs":1,"learning_rate":0.000001,"batch_size":512}'; B2=$VER; promote "$B2" "model B v2 (regressed)"

mk() { uv run --project worker-runtime python scripts/make_drift_batch.py "$W/$1.safetensors" "${@:2}"; }
events() { http GET "/v1/drift-events?project_id=$PROJ&model_id=$1" "$OP"; expect 200 "drift events listed"; }
check() { # model file expected-total-events → last event JSON in $EV
  local m=$1 f=$2 n=$3
  http POST "/v1/drift-events?project_id=$PROJ&model_id=$m" "$OP" "@$W/$f.safetensors"; expect 202 "drift batch $f queued"
  wait_for "drift check $f finished" 120 "/v1/drift-events?project_id=$PROJ&model_id=$m" "$OP" "len(d['items'])==$n"
  EV=$(echo "$BODY" | py "json.dumps(d['items'][0])")
}
ev() { echo "$EV" | py "$1"; }

# --- A1: in-distribution labelled batch, equivalent models → no signal -------------------------------------------------
mk a1 --seed 21 --rows 400
check "$MA" a1 1
[ "$(ev "(d['triggered'], d['recommendation'], d['evidence_basis'], d['regression'], d['repair_id'])")" = "(False, 'none', 'labelled', False, None)" ] || fail "A1 must be no signal: $EV"
[ "$(ev "d['baseline_degraded']")" = False ] || fail "A1 must not be below baseline: $EV"
ok "A1 in-distribution labelled batch, equivalent versions → recommendation none, no repair, not below baseline"

# --- A2: shifted labelled batch: drift detected, but rolling back is not shown to help → review, NO repair ---------------
mk a2 --seed 22 --rows 400 --shift 1.5
check "$MA" a2 2
[ "$(ev "(d['triggered'], d['recommendation'], d['evidence_basis'], d['regression'], d['repair_id'])")" = "(True, 'review', 'labelled', False, None)" ] || fail "A2 must be review without a repair: $EV"
[ "$(ev "d['baseline_degraded'] and d['baseline_accuracy'] > d['current_accuracy']")" = True ] || fail "A2 accuracy must be measurably below the frozen baseline: $EV"
ok "A2 drift with labels, earlier version not better → review, no repair; accuracy is below the frozen baseline"

# --- A3: shifted UNlabelled batch: base-spec behaviour, flagged covariate_only ---------------------------------------------
mk a3 --seed 23 --rows 400 --shift 1.5 --unlabelled
check "$MA" a3 3
[ "$(ev "(d['triggered'], d['recommendation'], d['evidence_basis'], d['batch_n'])")" = "(True, 'rollback', 'covariate_only', None)" ] || fail "A3 must propose rollback as covariate_only: $EV"
REP_A=$(ev "d['repair_id']"); [ "$REP_A" != None ] || fail "A3 must create a repair"
http GET "/v1/repair-requests/$REP_A" "$OP"; expect 200 "system repair readable"
SYSTEM_USER=6ba7b812-9dad-11d1-80b4-00c04fd430c8   # uuid.NameSpaceOID, the non-authenticating system user (SEC-AUTH-10)
[ "$(echo "$BODY" | py "(d['type'], d['status'], d['requested_by'], d['approved_by'])")" = "('drift', 'pending_approval', '$SYSTEM_USER', None)" ] || fail "drift repair must be a pending system request: $BODY"
ok "A3 unlabelled drift → rollback proposal (basis covariate_only: nothing shows the older model is better), pending a human"

# --- A4: another drifted batch while a repair is open → recommendation repeated, no duplicate ------------------------------
mk a4 --seed 24 --rows 400 --shift 1.5 --unlabelled
check "$MA" a4 4
[ "$(ev "(d['recommendation'], d['repair_id'])")" = "('rollback', None)" ] || fail "A4 must not duplicate the open repair: $EV"
ok "A4 open repair is never duplicated"

# --- B1: no covariate drift, but the current version regressed against the previous one ------------------------------------
mk b1 --seed 31 --rows 400
check "$MB" b1 1
[ "$(ev "(d['triggered'], d['recommendation'], d['evidence_basis'], d['regression'])")" = "(False, 'rollback', 'labelled', True)" ] || fail "B1 must route a measured regression: $EV"
[ "$(ev "d['delta_accuracy_ci']['low'] > 0.2 and d['rollback_accuracy'] > d['current_accuracy']")" = True ] || fail "B1 interval must be entirely above zero: $EV"
REP_B=$(ev "d['repair_id']"); [ "$REP_B" != None ] || fail "B1 must create a repair"
ok "B1 measured regression (interval above zero) without KS drift → rollback proposal with labelled evidence"

# --- Governance: the system cannot approve; an operator cannot approve; a human admin can ----------------------------------
http POST "/v1/repair-requests/$REP_B/approve" "$OP" '{}'; expect 403 "operator cannot approve"
http POST "/v1/repair-requests/$REP_B/approve" "$ADA" '{}'; expect 204 "human admin approves the system-requested rollback"
http GET "/v1/models/$MB" "$OP"; [ "$(echo "$BODY" | py "d['current_version_id']")" = "$B1" ] || fail "model B must be rolled back to its previous version: $BODY"
ok "model B current version is the earlier, better version after approval"
http POST "/v1/repair-requests/$REP_B/approve" "$ADB" '{}'; [ "$CODE" = 409 ] || fail "replayed approval must be 409, got $CODE"; ok "replayed approval → 409"

# --- Invariant: nothing here ever became a forget request --------------------------------------------------------------------
http GET "/v1/repair-requests?limit=200" "$OP"; expect 200 "repair list"
[ "$(echo "$BODY" | py "sorted({r['type'] for r in d['items']})")" = "['drift']" ] || fail "only drift repairs may exist: $BODY"
ok "INVARIANT: drift and regression signals created only drift rollback proposals, never a forget request"
http GET "/v1/audit-logs?limit=200" "$ADA"; expect 200 "audit log"
echo "$BODY" | grep -q drift_detected || fail "audit must record drift_detected"; ok "audit records the routing decisions"
! grep -q "synthetic-5-" "$W/server.log" "$W/worker.log" 2>/dev/null || fail "synthetic sample IDs leaked into a log"
ok "no sample IDs in server or worker logs"
echo "DRIFT DEMO PASSED"
