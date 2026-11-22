SHELL := /bin/bash
COMPOSE := docker compose -f deploy/compose.dev.yml --env-file .env
.PHONY: demo-clean demo-phase2 demo-fault setup dev down reset migrate test-grants psql check-config fmt lint test test-int test-e2e demo fuzz-smoke build check

setup: ; @scripts/setup.sh
dev: ; @$(COMPOSE) up -d --wait postgres
down: ; @$(COMPOSE) down
reset: ; @read -p "Drop volumes and .data? [y/N] " a && [ "$$a" = y ] && $(COMPOSE) down -v && rm -rf .data
migrate: ; @set -a && . ./.env && set +a && go run ./control-plane/cmd/server migrate
bootstrap-admin: ; @set -a && . ./.env && set +a && go run ./control-plane/cmd/server bootstrap-admin
worker-host: ; @scripts/worker_host.sh
test-grants: ; @scripts/test_int.sh -run "Grants|Migrations"
psql: ; @$(COMPOSE) exec postgres sh -c 'PGPASSWORD="$$LETHE_APP_DB_PASSWORD" psql -h 127.0.0.1 -U lethe_app -d lethe'
check-config: ; @set -a && . ./.env && set +a && go run ./control-plane/cmd/server check-config

fmt: ; @gofmt -w control-plane compute-adapters && (cd worker-runtime && uv run ruff format .)
lint: ; @go vet ./... && scripts/static_gates.sh && (cd worker-runtime && uv run ruff check . && uv run pyright)
test: ; @go test -race -count=1 ./... && (cd worker-runtime && uv run pytest -q)
test-int: ; @scripts/test_int.sh ./...
test-e2e: demo demo-fault demo-phase2
demo-fault: ; @scripts/demo_cleanup.sh && scripts/demo_fault.sh
demo-phase2: ; @scripts/demo_cleanup.sh && scripts/demo_phase2.sh
fuzz-smoke: ; @go test -race -count=1 -run "Adversarial|Abuse" ./control-plane/internal/store ./control-plane/internal/workerapi ./control-plane/internal/api
build: ; @go build ./...
check: fmt lint test test-int build

demo-clean: ; @scripts/demo_cleanup.sh
demo: ; @scripts/demo_cleanup.sh && scripts/demo.sh
