# Sourced by scripts/demo_phase2.sh; uses its helpers (http, expect, py, ok, fail) and variables.
# Canary sample IDs: the dataset must be generated with ids = arange(7000000, 7000200) and the first forget
# request must use ids ["7000000","7000001"], so a grep for these values cannot match ports, timestamps or counts.
CANARIES="7000000 7000001"

# Call right after "exact forget repair submitted" (repair is still queued/running).
neg_pre() {
  local base="\"project_id\":\"$PROJ\",\"model_id\":\"$MODEL\""
  http POST /v1/repair-requests "" "{\"type\":\"forget\",$base,\"ids\":[\"5\"]}"; expect 401 "repair create requires auth"
  http POST /v1/repair-requests "$ADMIN" "{\"type\":\"forget\",$base,\"ids\":[]}"; expect 400 "empty id list rejected"
  http POST /v1/repair-requests "$ADMIN" "{\"type\":\"forget\",$base,\"ids\":[\"5\"],\"requested_by\":\"$APEMAIL\"}"; expect 400 "actor field in body rejected (unknown field)"
  http POST /v1/repair-requests "$ADMIN" "{\"type\":\"forget\",$base,\"ids\":[\"5\"],\"status\":\"completed\"}"; expect 400 "status field in body rejected"
  http POST /v1/repair-requests "$ADMIN" "{\"type\":\"forget\",$base,\"ids\":[\"$(printf 'a%.0s' $(seq 1 257))\"]}"; expect 400 "257-byte id rejected"
  http POST /v1/repair-requests "$ADMIN" "{\"type\":\"forget\",$base,\"ids\":[\"a\\u0001b\"]}"; expect 400 "control character in id rejected"
  http POST /v1/repair-requests "$ADMIN" "{\"type\":\"drift\",$base,\"ids\":[\"5\"]}"; expect 400 "drift repairs cannot be created by users"
  http POST /v1/repair-requests "$ADMIN" "$REPAIR" -H "Idempotency-Key: $IDEM"
  [ "$CODE" = 202 ] && [ "$(echo "$BODY" | py "d['id']")" = "$RID" ] || fail "idempotent replay must return the same repair ($CODE $BODY)"; ok "idempotent replay → same repair"
  http POST /v1/repair-requests "$ADMIN" "{\"type\":\"forget\",$base,\"ids\":[\"5\"]}" -H "Idempotency-Key: $IDEM"; expect 409 "same key, different body → 409"
  http POST /v1/repair-requests "$ADMIN" "$REPAIR"   # no key: identical request dedups to one job/repair
  [ "$CODE" = 202 ] && [ "$(echo "$BODY" | py "d['id']")" = "$RID" ] || fail "duplicate submit must collapse to one repair ($CODE $BODY)"; ok "duplicate submit → one repair"
  http POST /v1/repair-requests "$ADMIN" "{\"type\":\"forget\",$base,\"ids\":[\"9\"]}"
  { [ "$CODE" = 409 ] || [ "$CODE" = 429 ]; } || fail "second live repair for the model must be refused (409 one-active-per-model or 429 admission), got $CODE"; ok "second live repair refused → $CODE"
}

# Call after the poll loop reaches pending_approval, BEFORE the approver's call. $ADMIN is the requester here.
neg_sod() {
  http POST "/v1/repair-requests/$RID/approve" "$ADMIN" '{}'; expect 403 "requester cannot self-approve (separation of duties)"
  http POST "/v1/repair-requests/$RID/approve" "$OP" '{}'; expect 403 "operator cannot approve"
  http POST "/v1/repair-requests/$RID/reject" "$OP" '{}'; expect 403 "operator cannot reject"
  http GET "/v1/repair-requests/$RID" "$OP"; echo "$BODY" | py "d['status']=='pending_approval' and d['evaluation']['advisory_only'] and d['approximate']==False" | grep -q True || fail "status must be unchanged and advisory-only evidence shown"
  ok "failed approvals changed nothing"
}

# Call after "approved repair atomically promoted the candidate model" (candidate is current, SISA_MV superseded).
neg_post() {
  local base="\"project_id\":\"$PROJ\",\"model_id\":\"$MODEL\""
  http POST "/v1/repair-requests/$RID/approve" "$APPROVER" '{}'; expect 409 "replayed approve → 409, no second promotion"
  http POST "/v1/repair-requests/$RID/cancel" "$OP" '{}'; expect 409 "completed repair cannot be cancelled"
  http POST "/v1/repair-requests/$RID/reject" "$APPROVER" '{}'; expect 409 "completed repair cannot be rejected"
  http POST /v1/repair-requests "$ADMIN" "{\"type\":\"rollback\",$base,\"rollback_to_version_id\":\"$SISA_MV\"}"; expect 409 "rollback to a pre-forget version denied (fail closed)"
  echo "$BODY" | grep -q policy_denied || fail "rollback denial should carry policy_denied: $BODY"

  http POST "/v1/datasets/$DS/versions?parent_version_id=$CANDIDATE_DSV" "$OP" "@$W/data.safetensors"; expect 409 "upload onto a tombstoned chain refused"
  echo "$BODY" | grep -q forgotten_id_reintroduced || fail "expected forgotten_id_reintroduced: $BODY"

  http POST /v1/repair-requests "$ADMIN" "{\"type\":\"forget\",$base,\"ids\":[\"7000000\"]}"; expect 202 "re-forgetting an already forgotten id is accepted"
  local R2; R2=$(echo "$BODY" | py "d['id']") S2=""
  for _ in $(seq 1 120); do
    http GET "/v1/repair-requests/$R2" "$OP"; S2=$(echo "$BODY" | py "d['status']")
    [ "$S2" = infeasible ] && break; case "$S2" in failed|cancelled|completed|pending_approval) fail "re-forget ended $S2: $BODY";; esac; sleep 0.5
  done
  echo "$BODY" | py "d['status']=='infeasible' and d['infeasible_code']=='already_forgotten' and d['already_forgotten_count']==1 and d['forgotten_count']==0" | grep -q True \
    || fail "expected infeasible/already_forgotten with counts only: $BODY"; ok "re-forget → infeasible (already_forgotten), idempotent, counts only"
  http GET "/v1/models/$MODEL" "$OP"; [ "$(echo "$BODY" | py "d['current_version_id']")" = "$CANDIDATE" ] || fail "infeasible repair must not move the model"; ok "model unchanged by infeasible repair"

  local VPW="Vw-$(openssl rand -hex 12)" VEM="viewer-$(openssl rand -hex 3)@lethe.local"
  http POST /v1/users "$ADMIN" "{\"email\":\"$VEM\",\"password\":\"$VPW\",\"role\":\"viewer\"}"; expect 201 "viewer created"
  http POST /v1/auth/login "" "{\"email\":\"$VEM\",\"password\":\"$VPW\"}"; expect 200 "viewer login"; local VIEWER; VIEWER=$(echo "$BODY" | py "d['token']")
  http GET "/v1/repair-requests/$RID" "$VIEWER"; expect 200 "viewer can read a repair"
  echo "$BODY" | grep -q '"reason"' && fail "viewer must not see reason"; ok "reason hidden from viewer"
  http GET "/v1/repair-requests/$RID" "$OP"; echo "$BODY" | grep -q '"reason"' || fail "operator should see reason"; ok "reason visible to operator"
  http POST /v1/repair-requests "$VIEWER" "{\"type\":\"forget\",$base,\"ids\":[\"5\"]}"; expect 403 "viewer cannot create repairs"

  local OUT=""
  for p in "/v1/repair-requests/$RID" "/v1/repair-requests?limit=50" "/v1/models/$MODEL/versions" "/v1/jobs" "/v1/audit-logs?limit=200"; do
    http GET "$p" "$OP"; OUT="$OUT$BODY"
  done
  for c in $CANARIES; do
    echo "$OUT" | grep -q "$c" && fail "sample-ID canary $c in a response or audit"
    grep -q "$c" "$W/server.log" "$W/worker.log" && fail "sample-ID canary $c in logs"
  done; ok "no sample IDs in responses, audit or logs"
  echo "$OUT" | grep -qE 'id_list|exclusion|safetensors|"uri"|job_spec' && fail "repair responses leak internals"; ok "repair responses expose no artifacts or storage keys"
  echo "$OUT" | grep -qiE 'erased|deleted|compliant|data_erased' && fail "wording implies erasure (SEC-DATA-08)"; ok "wording lint: no erased/deleted/compliant"
}
