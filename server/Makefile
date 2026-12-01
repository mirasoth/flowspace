# flowspace — Makefile
#
# Build/test/lint the Go service. For a local dependency stack (PostgreSQL +
# MinIO), deploy the Helm chart in charts/flowspace, or point the vars below
# at services you run yourself.
#
# Run `make` (or `make help`) to list every target.

GO            ?= go
GOFMT         ?= gofmt
GOLANGCI_LINT ?= golangci-lint
OAPI_CODEGEN  ?= $(HOME)/go/bin/oapi-codegen

# Integration-test connection info. Bring up deps via the Helm chart
# (charts/flowspace) or supply your own PostgreSQL/MinIO endpoints.
PG_DSN        ?= postgres://postgres:postgres@127.0.0.1:6543/flowspace?sslmode=disable
S3_ENDPOINT   ?= 127.0.0.1:9100
S3_ACCESS_KEY ?= mizar
S3_SECRET_KEY ?= mizar@minio

# Opt-in real-agent sandbox test:
#   make test-integration TEST_AGENT_URL=ws://127.0.0.1:18618/acp
TEST_AGENT_URL ?=
# Bucket the real agent syncs from; must match the agent's content source.
TEST_S3_BUCKET ?=

.DEFAULT_GOAL := help

.PHONY: build tidy generate-api check-api fmt format autofix fmt-check vet lint \
        test test-integration check ci help

## ---- build ------------------------------------------------------

build: ## Build the server binary
	$(GO) build -o bin/flowspace-server ./cmd/flowspace-server

tidy: ## Run go mod tidy
	$(GO) mod tidy

generate-api: ## Regenerate gin server + Go client from openapi/flowspace.yaml
	$(OAPI_CODEGEN) -config oapi-codegen.yaml openapi/flowspace.yaml
	$(OAPI_CODEGEN) -config oapi-codegen-client.yaml openapi/flowspace.yaml

# Generated code must be byte-identical to what the spec produces. `git
# hash-object` is a portable content hash (macOS + Linux CI). The contract
# tests also compare the spec embedded in server.gen.go against the source.
check-api: ## Verify generated code matches the spec and the v0.1.0 baseline
	@before="$$(git hash-object internal/apigen/server.gen.go pkg/client/client.gen.go)"; \
	$(MAKE) generate-api >/dev/null || exit 1; \
	after="$$(git hash-object internal/apigen/server.gen.go pkg/client/client.gen.go)"; \
	if [ "$$before" != "$$after" ]; then \
		echo "generated API code is stale: run 'make generate-api' and commit the result"; \
		exit 1; \
	fi; \
	echo "generated API code matches openapi/flowspace.yaml"
	$(GO) test ./internal/api -count=1

## ---- quality ----------------------------------------------------

fmt: ## Format Go sources in place (gofmt + golangci-lint fixers)
	$(GOFMT) -w .
	@if command -v $(GOLANGCI_LINT) >/dev/null 2>&1; then \
		$(GOLANGCI_LINT) run --fix --build-tags integration ./...; \
	else \
		echo "$(GOLANGCI_LINT) not installed; skipping auto-fixers"; \
	fi

format: fmt ## Alias for `make fmt`

autofix: fmt ## Alias for `make fmt`

# gofmt -l is read-only: it lists files that need formatting and never writes.
fmt-check: ## Verify formatting without modifying files
	@out="$$($(GOFMT) -l .)"; \
	if [ -n "$$out" ]; then \
		echo "Unformatted files (run 'make fmt'):"; echo "$$out"; exit 1; \
	fi

vet: ## Run go vet (default + integration build tags)
	$(GO) vet ./...
	$(GO) vet -tags integration ./...

lint: ## Run golangci-lint (report only; no modifications)
	@if command -v $(GOLANGCI_LINT) >/dev/null 2>&1; then \
		$(GOLANGCI_LINT) run --build-tags integration ./...; \
	else \
		echo "$(GOLANGCI_LINT) not installed; skipping"; \
	fi

## ---- tests ------------------------------------------------------

test: ## Run unit tests (no external services needed)
	$(GO) test ./...

test-integration: ## Run integration tests (requires live PG/MinIO/agent)
	FLOWSPACE_TEST_DSN=$(PG_DSN) \
	FLOWSPACE_TEST_S3_ENDPOINT=$(S3_ENDPOINT) \
	FLOWSPACE_TEST_S3_ACCESS_KEY=$(S3_ACCESS_KEY) \
	FLOWSPACE_TEST_S3_SECRET_KEY=$(S3_SECRET_KEY) \
	FLOWSPACE_TEST_AGENT_URL=$(TEST_AGENT_URL) \
	FLOWSPACE_TEST_S3_BUCKET=$(TEST_S3_BUCKET) \
	$(GO) test -tags integration -count=1 ./internal/server/

## ---- aggregates -------------------------------------------------

check: fmt-check vet lint test check-api ## Pre-push gate: format + vet + lint + tests + API contract

ci: check test-integration ## Full CI: check + integration tests (requires live deps)

## ---- help -------------------------------------------------------

help: ## Show this help
	@printf "flowspace — available targets\n\n"
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-18s %s\n", $$1, $$2}'
	@printf "\n  %-18s %s\n" "" "(vars: GO GOFMT GOLANGCI_LINT OAPI_CODEGEN PG_DSN S3_ENDPOINT TEST_AGENT_URL TEST_S3_BUCKET)"
