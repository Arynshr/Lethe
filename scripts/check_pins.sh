#!/usr/bin/env bash
# Supply-chain invariants that are cheap and deterministic enough to run on every PR.
set -euo pipefail
cd "$(dirname "$0")/.."

fail() { echo "pin check: $*" >&2; exit 1; }

if grep -RqsE --exclude=check_pins.sh 'REPLACE_WITH_SHA|@latest' .github scripts Makefile; then
	fail "placeholder or @latest reference found"
fi

while IFS= read -r ref; do
	[[ "$ref" =~ @[0-9a-f]{40}$ ]] || fail "GitHub Action is not pinned to a full commit SHA: $ref"
done < <(sed -nE 's/^[[:space:]]*-[[:space:]]*uses:[[:space:]]*([^ #]+).*/\1/p' .github/workflows/*.yml)

test -s go.sum || fail "go.sum is missing or empty"
test -s worker-runtime/uv.lock || fail "worker-runtime/uv.lock is missing or empty"
grep -q '^version = 1$' worker-runtime/uv.lock || fail "uv.lock does not use the expected hashed lock format"
test -s frontend/package-lock.json || fail "frontend/package-lock.json is missing or empty"
node -e '
const lock = require("./frontend/package-lock.json");
const root = lock.packages?.[""];
if (!root) process.exit(1);
for (const [kind, dependencies] of Object.entries({ dependencies: root.dependencies, devDependencies: root.devDependencies })) {
  for (const [name, version] of Object.entries(dependencies ?? {})) {
    if (!/^\d+\.\d+\.\d+$/.test(version)) {
      console.error(`pin check: frontend ${kind} entry ${name} is not exact: ${version}`);
      process.exit(1);
    }
  }
}
' || fail "frontend dependency pins are invalid"

echo "pin check passed"
