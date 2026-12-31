PROFILE ?= baseline
GOSIGFMT := go run github.com/SaintMaximov/gosigfmt/cmd/gosigfmt@v1.0.0
.DEFAULT_GOAL := help
.PHONY: help up down run test test-unit test-integration fmt lint load-test

help: ## Show commands and load profiles
	@awk -F ':.*## ' '/^[a-z-]+:.*## / { printf "  %-18s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)
	@echo "Profiles: baseline mixed max-offers high-rps large-batch stress"

export PROFILE

up: ## Start the local service with migrations and seed data
	docker compose up --build --wait app

down: ## Stop the local stack and keep its database
	docker compose down

run: ## Run the Go service against a prepared local database
	go run ./cmd/server

test: test-unit test-integration ## Run unit and integration tests

test-unit: ## Run tests without Docker
	go test ./internal/... ./cmd/...

test-integration: ## Run PostgreSQL integration tests (Docker required)
	go test -count=1 ./tests/integration/...

fmt: ## Format Go files and wrap long signatures
	go fmt ./...
	$(GOSIGFMT) -w ./...

lint: ## Check Go signatures and run golangci-lint
	$(GOSIGFMT) -l ./...
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0 run ./...

load-test: ## Run an isolated two-instance k6 profile (PROFILE=baseline)
	@set -eu; \
	case "$$PROFILE" in baseline|mixed|max-offers|high-rps|large-batch|stress) ;; *) echo "Invalid PROFILE" >&2; exit 2;; esac; \
	mkdir -p reports; \
	run=$$(mktemp -d reports/load-XXXXXXXX); \
	project=phones-$$(basename "$$run" | tr '[:upper:]' '[:lower:]'); \
	stack() { docker compose -p "$$project" -f compose.yaml -f compose.load.yaml "$$@"; }; \
	trap 'stack down -v --remove-orphans --rmi local' EXIT; \
	trap 'exit 130' INT TERM; \
	stack up --build --wait app-a app-b; \
	echo "Report: $$run"; \
	watch_sql="SELECT now(), (SELECT count(*) FROM check_tasks WHERE status='pending'), (SELECT count(*) FROM check_tasks WHERE status='reserved')"; \
	stack exec -d db sh -c 'printf "%s\n" "$$1" "\watch 10" | psql -XAt -v ON_ERROR_STOP=1 -U phones > /tmp/queue.log' sh "$$watch_sql"; \
	rc=0; stack run --rm -T -e PROFILE k6 > "$$run/summary.log" 2>&1 || rc=$$?; \
	cat "$$run/summary.log"; \
	stack exec -T db cat /tmp/queue.log > "$$run/queue.log" && test -s "$$run/queue.log" && \
	stack exec -T db psql -XAt -U phones -c "$$watch_sql" >> "$$run/queue.log" && \
	stack exec -T db psql -X -U phones -c "SELECT advertiser_id,status,count(*) FROM check_tasks GROUP BY 1,2 ORDER BY 1,2" > "$$run/outcomes.log" || { [ "$$rc" != 0 ] || rc=1; }; \
	exit "$$rc"
