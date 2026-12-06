SHELL := /bin/bash
COMPOSE := docker compose -f deploy/compose.dev.yml --env-file .env
.PHONY: init serve doctor demo-clean demo-setup demo-ui demo-evidence demo-phase2 demo-phase3 demo-fault setup dev down reset migrate bootstrap-admin test-grants psql check-config fmt format-check lint test test-int test-e2e demo fuzz-smoke supply-chain-check build-ui build check

setup: ; @scripts/setup.sh
init: setup migrate bootstrap-admin build-ui
dev: ; @$(COMPOSE) up -d --wait postgres
down: ; @$(COMPOSE) down
reset: ; @read -p "Drop volumes and .data? [y/N] " a && [ "$$a" = y ] && $(COMPOSE) down -v && rm -rf .data
migrate: ; @set -a && . ./.env && set +a && go run ./control-plane/cmd/server migrate
bootstrap-admin: ; @set -a && . ./.env && set +a && go run ./control-plane/cmd/server ensure-admin
serve: ; @set -a && . ./.env && set +a && go run ./control-plane/cmd/server serve
doctor: ; @set -a && . ./.env && set +a && go run ./control-plane/cmd/server check-ready && scripts/worker_host.sh --check
worker-host: ; @scripts/worker_host.sh
test-grants: ; @scripts/test_int.sh -run "Grants|Migrations"
psql: ; @$(COMPOSE) exec postgres sh -c 'PGPASSWORD="$$LETHE_APP_DB_PASSWORD" psql -h 127.0.0.1 -U lethe_app -d lethe'
check-config: ; @set -a && . ./.env && set +a && go run ./control-plane/cmd/server check-config

fmt: ; @gofmt -w control-plane compute-adapters && (cd worker-runtime && uv run --no-sync ruff format .)
format-check: ; @test -z "$$(gofmt -l control-plane compute-adapters)" && (cd worker-runtime && uv run --no-sync ruff format --check .)
lint: ; @go vet ./... && scripts/static_gates.sh && (cd worker-runtime && uv run --no-sync ruff check . && uv run --no-sync pyright) && (cd frontend && npm run lint)
test: ; @go test -race -count=1 ./... && (cd worker-runtime && uv run --no-sync pytest -q) && (cd frontend && npm test -- --run)
test-int: ; @scripts/test_int.sh ./...
test-e2e: demo-evidence demo demo-fault demo-phase2 demo-phase3
demo-fault: ; @scripts/demo_cleanup.sh && scripts/demo_fault.sh
demo-phase2: ; @scripts/demo_cleanup.sh && scripts/demo_phase2.sh
demo-phase3: ; @scripts/demo_cleanup.sh && bash scripts/demo_phase3.sh
fuzz-smoke: ; @go test -race -count=1 -run "Adversarial|Abuse" ./control-plane/internal/store ./control-plane/internal/workerapi ./control-plane/internal/api
supply-chain-check: ; @bash scripts/check_pins.sh
build-ui: ; @cd frontend && npm run build
build: build-ui ; @go build ./...
check: supply-chain-check format-check lint test test-int build

demo-clean: ; @scripts/demo_cleanup.sh
demo-setup: ; @scripts/demo_setup.sh
demo-evidence: ; @scripts/demo_cleanup.sh && scripts/demo_evidence.sh
demo-ui: ; @cd frontend && npx playwright test -c playwright.real.config.ts
demo: ; @scripts/demo_cleanup.sh && scripts/demo.sh
