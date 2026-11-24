#!/usr/bin/env bash
# Static gates (testing.md §5). Fails on forbidden APIs / patterns.
set -u; fail=0
chk() { if grep -rnE --include="$2" "$1" "${@:3}" 2>/dev/null | grep -v '_test\.go'; then echo "GATE FAIL: $1"; fail=1; fi; }
chk 'math/rand"|"os/exec"' '*.go' control-plane compute-adapters
chk 'fmt\.Print' '*.go' control-plane compute-adapters
chk 'os\.Getenv' '*.go' control-plane/cmd control-plane/internal/auth control-plane/internal/queue
chk '\bpickle\b|torch\.load|joblib|dill|cloudpickle|marshal|shelve|yaml\.load\(|\beval\(|\bexec\(|subprocess|shell=True|verify=False|allow_pickle=True' '*.py' worker-runtime/lethe_worker
chk '\bprint\(' '*.py' worker-runtime/lethe_worker
chk 'SELECT \*' '*.sql' control-plane/migrations
chk '[Ee]rased|[Cc]ompliant' '*.go' control-plane/internal
# status writes only via store.Transition; no string-built or SELECT * SQL (SEC-DB-05, SEC-API-05, SEC-DB-07)
if grep -rnE --include='*.go' 'UPDATE jobs SET status' control-plane | grep -v '_test\.go' | grep -v 'internal/store/jobs.go'; then echo "GATE FAIL: raw SET status"; fail=1; fi
if grep -rnE --include='*.go' 'UPDATE repair_requests SET status' control-plane | grep -v '_test\.go' | grep -v 'internal/store/repair.go'; then echo "GATE FAIL: raw repair SET status"; fail=1; fi
chk 'fmt\.Sprintf\(.*(SELECT|INSERT|UPDATE|DELETE) ' '*.go' control-plane
chk 'SELECT \*' '*.go' control-plane
for ext in '*.ts' '*.tsx'; do
  chk 'localStorage|dangerouslySetInnerHTML|innerHTML|document\.write|new Function|eval\(' "$ext" frontend/src
done
# A broad ignore rule must not make local frontend sources disappear from clean CI checkouts.
ignored_frontend=$(git ls-files --others --ignored --exclude-standard -- frontend/src)
if [ -n "$ignored_frontend" ]; then
  printf '%s\n' "$ignored_frontend"
  echo "GATE FAIL: frontend source files are ignored by Git"
  fail=1
fi
exit $fail
