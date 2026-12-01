# flowspace web — Makefile
#
# Format/lint the build-less reference UI (plain HTML/JS/CSS). There is no
# bundler, no npm, no package.json: formatting and linting are done with
# prettier via npx so they work on any checkout without `npm install`.
#
# Run `make` (or `make help`) to list every target.

PRETTIER ?= prettier
# Globs are relative to this Makefile (web/), since `make -C web` cd's here
# before running. Covers every hand-written asset; binary images under
# assets/logos and assets/favicon are excluded by extension.
WEB_GLOBS := '**/*.{html,js,css,json,md}'

.DEFAULT_GOAL := help

.PHONY: format fmt-check lint check help

## ---- quality ----------------------------------------------------

format: ## Format web sources in place (prettier --write)
	$(PRETTIER) --single-quote --print-width 100 --write $(WEB_GLOBS)

# Read-only check: exits non-zero if any file would be reformatted.
fmt-check: ## Verify formatting without modifying files
	$(PRETTIER) --single-quote --print-width 100 --check $(WEB_GLOBS)

# Prettier in --check mode doubles as the linter for a build-less, dependency
# free project: there is no ESLint config and no transpile step to gate on.
lint: ## Lint web sources (prettier --check, report only)
	$(PRETTIER) --single-quote --print-width 100 --check $(WEB_GLOBS)

## ---- aggregates -------------------------------------------------

check: fmt-check lint ## Pre-push gate: format check + lint

## ---- help -------------------------------------------------------

help: ## Show this help
	@printf "flowspace web — available targets\n\n"
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-18s %s\n", $$1, $$2}'
	@printf "\n  %-18s %s\n" "" "(vars: PRETTIER)"
