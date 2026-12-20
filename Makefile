# make doesn't read .env: the binaries load it themselves, so quoted values
# work and real environment variables win over it.

# Variables
BINARY_NAME=paysplit-api
GOFLAGS=-v
GO=go

# DB Container Variables
DB_CONTAINER_NAME=paysplit_db

# Database tests (dbtest) use the throwaway db-test service from compose.yaml.
# Set TEST_DATABASE_URL in the environment to use another server on this
# machine; database tests refuse any host but localhost or a loopback IP.
TEST_DATABASE_URL ?= postgres://paysplit_test@localhost:5433/postgres?sslmode=disable
export TEST_DATABASE_URL

# Tool versions, kept in step with .github/workflows/ci.yml
GOVULNCHECK_VERSION=v1.11.0


.PHONY: all admin build clean docs docs-check test test-e2e lint fmt fmt-check vet vuln hooks test-hooks test-db-up test-db-down docker-build ci run db-terminal db-logs install help

all: fmt test build

## build: Build the application
build:
	@echo "Building $(BINARY_NAME)..."
	$(GO) build $(GOFLAGS) -o bin/$(BINARY_NAME) ./cmd/api

## admin: Build the operator CLI (bin/paysplit-admin)
admin:
	$(GO) build $(GOFLAGS) -o bin/paysplit-admin ./cmd/paysplit-admin

## clean: Clean build artifacts
clean:
	@echo "Cleaning..."
	rm -rf bin/
	rm -f coverage.out coverage.html

## test: Run all tests (start the test database first: make test-db-up)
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

## fmt: Format code, then run go vet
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

## ci: Run most CI checks locally (make test-db-up first; CI also verifies and tidies modules, builds, and requires DB tests)
ci: fmt-check docs-check vet lint test vuln test-hooks

## run: Build and run the application
run: build
	./bin/$(BINARY_NAME)


## db-terminal: Open psql on the local database container
db-terminal:
	docker exec -it $(DB_CONTAINER_NAME) sh -c 'psql -U "$$POSTGRES_USER" -d "$$POSTGRES_DB"'


## db-logs: Follow the Postgres logs (Ctrl-C to stop)
db-logs:
	docker logs -f $(DB_CONTAINER_NAME)

## install: Download dependencies and tidy go.mod and go.sum
install:
	$(GO) mod download
	$(GO) mod tidy

## help: Show this help message
help:
	@echo "Usage: make [target]"
	@sed -n 's/^## //p' $(MAKEFILE_LIST) | awk '{ i = index($$0, ":"); printf "  %-14s %s\n", substr($$0, 1, i - 1), substr($$0, i + 2) }'

## docker-build: Build the API image (paysplit-api:dev)
docker-build:
	docker build -t paysplit-api:dev .

# Every package directory, the entry point first. swag reads annotations and
# types only from the directories it is given.
SWAG_DIRS = $(shell $(GO) list -f '{{.Dir}}' ./cmd/api ./internal/... | sed 's|^$(CURDIR)/|./|' | paste -sd, -)

## docs: Format the swag annotations in cmd and internal, then generate the OpenAPI 2.0 spec in api/
docs:
	$(GO) tool swag fmt -d $(SWAG_DIRS)
	$(GO) tool swag init --parseInternal -g main.go -d $(SWAG_DIRS) -o api --ot json,yaml
	mv api/swagger.json api/openapi.json
	mv api/swagger.yaml api/openapi.yaml

## docs-check: Regenerate the spec; fail if api, cmd or internal then has uncommitted changes (commit first)
docs-check: docs
	@out="$$(git status --porcelain -- api cmd internal)"; if [ -n "$$out" ]; then echo "run make docs and commit:"; echo "$$out"; git diff --stat; exit 1; fi
