#!/usr/bin/env bash
# Prepare the accepted evidence-first browser demo against an already-running local control plane.
# Secrets are written once to gitignored mode-0600 files and are never printed.
set -euo pipefail
cd "$(dirname "$0")/.."

[ -f .env ] || { echo "demo-setup: run make setup first" >&2; exit 1; }
set -a; . ./.env; set +a
API="${LETHE_API_URL:-http://127.0.0.1:8080}"
OUT=.data/demo
mkdir -p "$OUT"
chmod 700 "$OUT"

curl -fsS "$API/readyz" >/dev/null || { echo "demo-setup: start the control plane first" >&2; exit 1; }
go run ./control-plane/cmd/server ensure-admin >/dev/null

json_field() { python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"; }
login_body=$(python3 -c 'import json,os; print(json.dumps({"email":os.environ["LETHE_BOOTSTRAP_ADMIN_EMAIL"],"password":os.environ["LETHE_BOOTSTRAP_ADMIN_PASSWORD"]}))')
admin_response=$(curl -fsS "$API/v1/auth/login" -H 'Content-Type: application/json' --data-binary "$login_body")
admin_token=$(printf '%s' "$admin_response" | json_field token)

create_user() {
  local email=$1 password=$2 role=$3 body
  body=$(python3 -c 'import json,sys; print(json.dumps({"email":sys.argv[1],"password":sys.argv[2],"role":sys.argv[3]}))' "$email" "$password" "$role")
  curl -fsS "$API/v1/users" -H "Authorization: Bearer $admin_token" -H 'Content-Type: application/json' --data-binary "$body" >/dev/null
}
credentials_valid=false
if [ -f "$OUT/credentials.env" ] && [ "$(stat -c '%a' "$OUT/credentials.env")" = 600 ]; then
  set -a; . "$OUT/credentials.env"; set +a
  credentials_valid=true
  for pair in "$OPERATOR_EMAIL:$OPERATOR_PASSWORD" "$ADMIN_A_EMAIL:$ADMIN_A_PASSWORD" "$ADMIN_B_EMAIL:$ADMIN_B_PASSWORD"; do
    email=${pair%%:*}; password=${pair#*:}
    body=$(python3 -c 'import json,sys; print(json.dumps({"email":sys.argv[1],"password":sys.argv[2]}))' "$email" "$password")
    status=$(curl -sS -o /dev/null -w '%{http_code}' "$API/v1/auth/login" -H 'Content-Type: application/json' --data-binary "$body")
    [ "$status" = 200 ] || credentials_valid=false
  done
fi
if [ "$credentials_valid" != true ]; then
  operator_email="operator-$(openssl rand -hex 4)@lethe.local"
  admin_a_email="admin-a-$(openssl rand -hex 4)@lethe.local"
  admin_b_email="admin-b-$(openssl rand -hex 4)@lethe.local"
  operator_password="Demo-$(openssl rand -hex 12)"
  admin_a_password="Demo-$(openssl rand -hex 12)"
  admin_b_password="Demo-$(openssl rand -hex 12)"
  echo "demo-setup: creating demo users"
  create_user "$operator_email" "$operator_password" operator
  create_user "$admin_a_email" "$admin_a_password" admin
  create_user "$admin_b_email" "$admin_b_password" admin
  umask 077
  printf 'OPERATOR_EMAIL=%q\nOPERATOR_PASSWORD=%q\nADMIN_A_EMAIL=%q\nADMIN_A_PASSWORD=%q\nADMIN_B_EMAIL=%q\nADMIN_B_PASSWORD=%q\n' \
    "$operator_email" "$operator_password" "$admin_a_email" "$admin_a_password" "$admin_b_email" "$admin_b_password" > "$OUT/credentials.env"
  chmod 600 "$OUT/credentials.env"
else
  echo "demo-setup: existing demo users are valid"
fi

python3 - "$OUT/manifest-register.json" plugins/unlearning_strategies/*/*/manifest.json <<'PY'
import json, pathlib, sys
pathlib.Path(sys.argv[1]).write_text(json.dumps({"manifests": [json.loads(pathlib.Path(p).read_text()) for p in sys.argv[2:]]}), encoding="utf-8")
PY
worker_valid=false
if [ -f "$OUT/worker.env" ] && [ "$(stat -c '%a' "$OUT/worker.env")" = 600 ]; then
  set -a; . "$OUT/worker.env"; set +a
  status=$(curl -sS -o "$OUT/worker-register-response.json" -w '%{http_code}' "$API/v1/worker/strategies" -H "Authorization: Bearer $LETHE_WORKER_TOKEN" -H 'Content-Type: application/json' --data-binary "@$OUT/manifest-register.json")
  [ "$status" = 200 ] && worker_valid=true
  [ "$status" != 409 ] || { echo "demo-setup: installed strategy content changed without a version bump" >&2; exit 1; }
fi
if [ "$worker_valid" != true ]; then
  worker_body=$(python3 -c 'import json,secrets; print(json.dumps({"name":"demo-"+secrets.token_hex(4),"backend_type":"local"}))')
  echo "demo-setup: creating demo worker"
  worker_response=$(curl -fsS "$API/v1/workers" -H "Authorization: Bearer $admin_token" -H 'Content-Type: application/json' --data-binary "$worker_body")
  LETHE_WORKER_TOKEN=$(printf '%s' "$worker_response" | json_field token)
  export LETHE_WORKER_TOKEN
  umask 077
  printf 'LETHE_WORKER_TOKEN=%q\n' "$LETHE_WORKER_TOKEN" > "$OUT/worker.env"
  chmod 600 "$OUT/worker.env"
  status=$(curl -sS -o "$OUT/worker-register-response.json" -w '%{http_code}' "$API/v1/worker/strategies" -H "Authorization: Bearer $LETHE_WORKER_TOKEN" -H 'Content-Type: application/json' --data-binary "@$OUT/manifest-register.json")
  [ "$status" = 200 ] || { echo "demo-setup: worker strategy registration failed with HTTP $status" >&2; exit 1; }
else
  echo "demo-setup: existing demo worker is valid"
fi

strategies=$(curl -fsS "$API/v1/strategies" -H "Authorization: Bearer $admin_token")
echo "demo-setup: enabling CPU strategies"
printf '%s' "$strategies" | python3 -c 'import json,pathlib,sys; current={(m["name"],m["version"]) for m in (json.loads(pathlib.Path(p).read_text()) for p in sys.argv[1:])}; data=json.load(sys.stdin); print("\n".join(i["id"] for i in data["items"] if (i["name"],i["version"]) in current and i["name"] in {"sisa","gradient_reversal","fisher_diag","nb_decrement"}))' plugins/unlearning_strategies/*/*/manifest.json | while IFS= read -r strategy_id; do
  [ -z "$strategy_id" ] || curl -fsS -X POST "$API/v1/strategies/$strategy_id/enable" -H "Authorization: Bearer $admin_token" -H 'Content-Type: application/json' --data '{}' >/dev/null
done

echo "demo-setup: generating synthetic assets"
uv run --project worker-runtime python scripts/generate_synthetic.py "$OUT/backdoor.parquet" --manifest "$OUT/backdoor-manifest.json" --seed 7 --rows 600 --poison-fraction 0.05
uv run --project worker-runtime python scripts/generate_synthetic.py "$OUT/clean.parquet" --manifest "$OUT/clean-manifest.json" --seed 11 --rows 600 --poison-fraction 0
python3 - "$OUT/backdoor-manifest.json" "$OUT/poison-ids.txt" "$OUT/clean-manifest.json" "$OUT/clean-ids.txt" "$OUT/probe.json" <<'PY'
import json, pathlib, sys
poison = json.loads(pathlib.Path(sys.argv[1]).read_text())
clean = json.loads(pathlib.Path(sys.argv[3]).read_text())
ids = poison["label_flip_ids"] + poison["backdoor_ids"]
pathlib.Path(sys.argv[2]).write_text("\n".join(ids) + "\n", encoding="utf-8")
pathlib.Path(sys.argv[4]).write_text(f"synthetic-{clean['seed']}-0\n", encoding="utf-8")
pathlib.Path(sys.argv[5]).write_text(json.dumps(poison["backdoor_probe"]), encoding="utf-8")
PY
chmod 600 "$OUT"/*
echo "demo-setup: assets and protected credentials are ready under .data/demo"
