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

echo "pin check passed"
