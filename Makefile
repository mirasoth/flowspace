# flowspace — Makefile
#
# Builds/tests/lints the Go service. For a local dependency stack (PostgreSQL
# + MinIO), deploy the Helm chart in charts/flowspace, or point the vars below
# at services you run yourself.

GO ?= go
OAPI_CODEGEN ?= $(HOME)/go/bin/oapi-codegen

# Integration-test connection info. Bring up deps via the Helm chart
# (charts/flowspace) or supply your own PostgreSQL/MinIO endpoints.
PG_DSN ?= postgres://postgres:postgres@127.0.0.1:6543/flowspace?sslmode=disable
S3_ENDPOINT ?= 127.0.0.1:9100
S3_ACCESS_KEY ?= mizar
S3_SECRET_KEY ?= mizar@minio

# Opt-in real-agent sandbox test:
#   make test-integration TEST_AGENT_URL=ws://127.0.0.1:18618/acp
TEST_AGENT_URL ?=
# Bucket the real agent syncs from; must match the agent's content source.
TEST_S3_BUCKET ?=

.PHONY: build tidy generate-api format lint autofix \
        go-fmt go-fmt-check vet go-lint go-lint-fix \
        test test-integration check ci help

## ----------------------------- build -----------------------------

build: ## Build the server binary
	$(GO) build -o bin/flowspace-server ./cmd/flowspace-server

tidy: ## go mod tidy
	$(GO) mod tidy

## ----------------------------- codegen ---------------------------

generate-api: ## Regenerate the API server from openapi/flowspace.yaml
	$(OAPI_CODEGEN) -config oapi-codegen.yaml openapi/flowspace.yaml

## ----------------------------- quality ---------------------------

# format: rewrite Go sources in place to canonical form.
# Runs gofmt then golangci-lint's auto-fixers (gofumpt, gofmt, goimports).
format: go-fmt go-lint-fix ## Auto-format Go sources (gofmt + golangci-lint fixers)

# lint: report all formatting and lint issues without modifying files.
# Exits non-zero if anything is off; safe to run in CI / pre-push.
lint: go-fmt-check vet go-lint ## Check format + vet + lint (no modifications)

# autofix: convenience alias for format. Applies all safe auto-fixes.
autofix: format ## Alias for `make format`

go-fmt: ## Format Go sources (gofmt)
	$(GO) fmt ./...

go-fmt-check: ## Verify Go formatting without modifying files
	@out="$$($(GO) fmt ./...)"; if [ -n "$$out" ]; then echo "$$out"; exit 1; fi

vet: ## Static analysis
	$(GO) vet ./...
	$(GO) vet -tags integration ./...

go-lint: ## golangci-lint (skipped when not installed)
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run --build-tags integration ./...; \
	else \
		echo "golangci-lint not installed; skipping (go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest)"; \
	fi

go-lint-fix: ## golangci-lint --fix (skipped when not installed)
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run --fix --build-tags integration ./...; \
	else \
		echo "golangci-lint not installed; skipping (go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest)"; \
	fi

test: ## Unit tests
	$(GO) test ./...

test-integration: ## Integration tests against the local stack deps
	FLOWSPACE_TEST_DSN=$(PG_DSN) \
	FLOWSPACE_TEST_S3_ENDPOINT=$(S3_ENDPOINT) \
	FLOWSPACE_TEST_S3_ACCESS_KEY=$(S3_ACCESS_KEY) \
	FLOWSPACE_TEST_S3_SECRET_KEY=$(S3_SECRET_KEY) \
	FLOWSPACE_TEST_AGENT_URL=$(TEST_AGENT_URL) \
	FLOWSPACE_TEST_S3_BUCKET=$(TEST_S3_BUCKET) \
	$(GO) test -tags integration -count=1 ./internal/server/

check: lint test ## Pre-push gate: format-check + vet + lint + unit tests

ci: check test-integration ## Full CI: check + integration tests (requires running deps)

## ----------------------------- help ------------------------------

help:
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-18s %s\n", $$1, $$2}'
	@printf "  %-18s %s\n" "" "(vars: PG_DSN S3_ENDPOINT TEST_AGENT_URL TEST_S3_BUCKET)"
