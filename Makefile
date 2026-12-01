# flowspace — root Makefile
#
# Dispatch targets to sub-projects (server / web). Run `make` alone to see
# every available target across both sides, or scope with the component name:
#   make -C server format     # Go formatting only
#   make -C web lint          # Web linting only
#   make check                # Pre-push gate on both server + web
#   make help                 # List all targets

.DEFAULT_GOAL := help

.PHONY: help build tidy generate-api check-api format fmt-check vet lint \
        test test-integration check ci \
        server web

## ---- convenience aliases ----------------------------------------

# These dispatch to the matching sub-Makefile targets so you can type just
# `make format` instead of `make -C server format && make -C web format`.

build: ## Build server binary (make -C server build)
	$(MAKE) -C server build

tidy: ## go mod tidy (make -C server tidy)
	$(MAKE) -C server tidy

generate-api: ## Regenerate gin server + Go client from openapi spec (make -C server generate-api)
	$(MAKE) -C server generate-api

check-api: ## Verify generated API code matches spec (make -C server check-api)
	$(MAKE) -C server check-api

format: ## Format Go + web sources in place (gofmt/golangci-lint fix + prettier --write)
	$(MAKE) -C server format
	$(MAKE) -C web format

fmt-check: ## Check formatting without modifying files (gofmt -l + prettier --check)
	$(MAKE) -C server fmt-check
	$(MAKE) -C web fmt-check

vet: ## Run go vet (make -C server vet)
	$(MAKE) -C server vet

lint: ## Lint Go + web sources (golangci-lint report + prettier --check)
	$(MAKE) -C server lint
	$(MAKE) -C web lint

test: ## Run unit tests (make -C server test)
	$(MAKE) -C server test

test-integration: ## Run integration tests (make -C server test-integration)
	$(MAKE) -C server test-integration

check: ## Pre-push gate: format + vet + lint + tests + API contract (both server & web)
	$(MAKE) -C server fmt-check
	$(MAKE) -C server vet
	$(MAKE) -C server lint
	$(MAKE) -C server test
	$(MAKE) -C server check-api
	$(MAKE) -C web fmt-check
	$(MAKE) -C web lint

ci: ## Full CI: check + integration tests (make -C server ci)
	$(MAKE) -C server ci

help: ## Show this help
	@printf "flowspace — available targets\n\n"
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-18s %s\n", $$1, $$2}'
	@printf "\n  %-18s %s\n" "" "(vars: GO GOFMT GOLANGCI_LINT PG_DSN S3_ENDPOINT TEST_AGENT_URL PRETTIER)"
