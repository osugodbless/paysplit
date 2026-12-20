# Load .env file automatically if it exists
ifneq (,$(wildcard ./.env))
    include .env
    export
endif

# Path to the database migration script
MIGRATE_SCRIPT := ./scripts/migrate.sh

# Variables
BINARY_NAME=paysplit-api
GOFLAGS=-v
GO=go

# DB Container Variables
DB_CONTAINER_NAME=paysplit_db
DB_USER ?= paysplit
DB_NAME ?= paysplitdb

# Database tests (dbtest) use the throwaway db-test service from compose.yaml.
# A TEST_DATABASE_URL in .env wins over this default.
TEST_DATABASE_URL ?= postgres://paysplit_test@localhost:5433/postgres?sslmode=disable

# Tool versions, kept in step with .github/workflows/ci.yml
GOVULNCHECK_VERSION=v1.11.0

# Build variables
VERSION?=$(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS=-ldflags "-X main.Version=$(VERSION)"

.PHONY: all admin build clean docs docs-check test test-e2e lint fmt fmt-check vet vuln hooks test-hooks test-db-up test-db-down docker-build ci run check-env migrate-up migrate-down migrate-status db-terminal db-logs install help

all: fmt test build

## build: Build the application
build:
	@echo "Building $(BINARY_NAME)..."
	$(GO) build $(GOFLAGS) $(LDFLAGS) -o bin/$(BINARY_NAME) ./cmd/api

## admin: Build the operator CLI (bin/paysplit-admin)
admin:
	$(GO) build $(GOFLAGS) $(LDFLAGS) -o bin/paysplit-admin ./cmd/paysplit-admin

## clean: Clean build artifacts
clean:
	@echo "Cleaning..."
	rm -rf bin/
	rm -f coverage.out coverage.html

## test: Run all tests
test:
	@echo "Running tests..."
	$(GO) test -race -coverprofile=coverage.out ./...
	$(GO) tool cover -func=coverage.out

## test-e2e: Run the end-to-end scenarios against the test database (make test-db-up first)
test-e2e:
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' REQUIRE_DB_TESTS=1 $(GO) test -race -count=1 ./test/e2e

## lint: Run linter
lint:
	golangci-lint run ./...

## fmt: Format code
fmt:
	$(GO) fmt ./...
	$(GO) vet ./...

## fmt-check: Fail if any Go file is not gofmt clean (changes nothing)
fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "not gofmt clean:"; echo "$$out"; exit 1; fi

## vet: Run go vet
vet:
	$(GO) vet ./...

## vuln: Scan for known vulnerabilities in code paths the module calls
vuln:
	$(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

## hooks: Install the pre-commit gate (format, vet, changed-package tests)
hooks:
	git config core.hooksPath scripts/githooks
	@echo "pre-commit hook installed from scripts/githooks"

## test-hooks: Test the pre-commit hook against throwaway repos
test-hooks:
	./scripts/githooks/pre-commit_test.sh

## test-db-up: Start the throwaway Postgres that database tests use (port 5433)
test-db-up:
	docker compose --profile test up -d --wait db-test

## test-db-down: Stop the test Postgres (its data is in memory and is discarded)
test-db-down:
	docker compose --profile test rm -sf db-test

## ci: Run the same checks as GitHub Actions, locally
ci: fmt-check docs-check vet lint test vuln test-hooks

## run: Build and run the application
run: build
	./bin/$(BINARY_NAME)


## check-env: Verify that DATABASE_URL is available
check-env:
	@if [ -z "$$DB_URL" ]; then \
		echo "Error: DATABASE_URL is not set. Define it in .env or pass it inline (e.g. make migrate-up DATABASE_URL=...)"; \
		exit 1; \
	fi

## migrate-up: Run all migrations up (auth -> profile -> content)
migrate-up: check-env
	@DATABASE_URL="$$DB_URL" $(MIGRATE_SCRIPT) up

## migrate-down: Roll back the last migration step in reverse order (content -> profile -> auth)
migrate-down: check-env
	@DATABASE_URL="$$DB_URL" $(MIGRATE_SCRIPT) down

## migrate-status: Check the current migration version for each module
migrate-status: check-env
	@DATABASE_URL="$$DB_URL" $(MIGRATE_SCRIPT) status

## db-terminal: Bring up psql interactive terminal
db-terminal:
	@echo "Waiting for Postgres to accept connections..."; \
	until docker exec -it $(DB_CONTAINER_NAME) psql -U $(DB_USER) -d $(DB_NAME) >/dev/null 2>&1; do sleep 1; done; \
	echo "Postgres ready"


## db-logs: Tail Postgres logs
db-logs:
	docker logs $(DB_CONTAINER_NAME)

## install: Download dependencies
install:
	$(GO) mod download
	$(GO) mod tidy

## help: Show this help message
help:
	@echo "Usage: make [target]"
	@sed -n 's/^##//p' $(MAKEFILE_LIST) | column -t -s ':' | sed -e 's/^/ /'

## docker-build: build the API image (paysplit-api:dev)
docker-build:
	docker build -t paysplit-api:dev .

# Every package directory, the entry point first. swag reads annotations and
# types only from the directories it is given.
SWAG_DIRS = $(shell $(GO) list -f '{{.Dir}}' ./cmd/api ./internal/... | sed 's|^$(CURDIR)/|./|' | paste -sd, -)

## docs: Generate the OpenAPI 2.0 (Swagger) spec in api/ from handler annotations
docs:
	$(GO) tool swag fmt -d $(SWAG_DIRS)
	$(GO) tool swag init --parseInternal -g main.go -d $(SWAG_DIRS) -o api --ot json,yaml
	mv api/swagger.json api/openapi.json
	mv api/swagger.yaml api/openapi.yaml

## docs-check: Fail if make docs would change any file (stale spec or unformatted annotations)
docs-check: docs
	@out="$$(git status --porcelain -- api cmd internal)"; if [ -n "$$out" ]; then echo "run make docs and commit:"; echo "$$out"; git diff --stat; exit 1; fi
