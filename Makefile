# SPDX-License-Identifier: Apache-2.0

GOLANGCI_LINT_VERSION := v2.15.0
GORELEASER_VERSION    := v2.20.3
SYFT_VERSION          := v1.57.2
ACTIONLINT_VERSION    := v1.7.12
# The Helm chart's tools (ADR-0018). scripts/helm-tools.sh builds them into bin/tools.
HELM_VERSION          := v4.3.2
KUBECONFORM_VERSION   := v0.8.0
KIND_VERSION          := v0.33.0
HELM_TOOLS := HELM_VERSION=$(HELM_VERSION) KUBECONFORM_VERSION=$(KUBECONFORM_VERSION) KIND_VERSION=$(KIND_VERSION)

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

VERSION_PKG := zentri.dev/zentri/pkg/version
LDFLAGS := -s -w -X $(VERSION_PKG).Version=$(VERSION) -X $(VERSION_PKG).Commit=$(COMMIT) -X $(VERSION_PKG).Date=$(DATE)
GOBUILD := CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)"

# GO_TAGS limit gotreesitter's hundreds of tree-sitter grammars to the four
# zentri parses, and leave out its copyleft ones. Every go command here reads
# them from GOFLAGS. A go command given its own -tags drops them, so
# scripts/test-integration.sh adds them to its own, .golangci.yml and
# .goreleaser.yaml list them too, and scripts/check-cgo.sh fails when either
# list stops matching.
export GO_TAGS := grammar_subset,grammar_subset_javascript,grammar_subset_typescript,grammar_subset_tsx,grammar_subset_python,gotreesitter_no_copyleft
export GOFLAGS += -tags=$(GO_TAGS)

SHELL_SCRIPTS := $(wildcard scripts/*.sh deploy/install/*.sh deploy/postgres/init/*.sh sandbox/openshell/images/*.sh) integrations/terminal/zt-paste integrations/terminal/test.sh integrations/github-check/check.sh integrations/github-check/report-budgets.sh
COMPOSE := docker compose -f deploy/docker-compose.yml
SLACK_BOT := cd integrations/slack-bot && pnpm
SITE := cd web/site && pnpm
DOCS := cd web/docs && pnpm

# The kit that make sandbox-image builds an image for.
AGENT ?= stub

.DEFAULT_GOAL := help
.PHONY: help build build-go build-slack-bot build-web test test-go test-slack-bot test-web test-install test-helm test-integration security-scan lint lint-go lint-helm lint-slack-bot lint-web lint-workflows slack-bot-install web-install docs-gen lighthouse dev e2e e2e-helm e2e-openshell sandbox-image release-dry-run demo demo-record clean

help: ## List targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-z0-9-]+:.*## / {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: build-go build-slack-bot build-web ## Build the Go binaries, the Slack bot, the site and the docs

build-go: ## Build bin/zentri, bin/zentri-server and the bin/zt symlink, and check they need no cgo
	$(GOBUILD) -o bin/zentri ./cli/cmd/zentri
	$(GOBUILD) -o bin/zentri-server ./server/cmd/zentri-server
	ln -sf zentri bin/zt
	scripts/check-cgo.sh

build-slack-bot: slack-bot-install ## Build the Slack bot into integrations/slack-bot/dist
	$(SLACK_BOT) build

test: test-go test-slack-bot test-web test-install test-helm ## Run the Go, Slack bot and web tests, the installer tests and the Helm chart tests

test-go: ## Run the Go unit tests with the race detector, and the terminal kit's smoke test
	go test -race ./...
	sh integrations/terminal/test.sh

test-install: ## Run install.sh, and install.ps1 when pwsh is on PATH, against signed fake releases on 127.0.0.1
	sh deploy/install/test.sh

test-helm: ## Render the Helm chart with values it must refuse and check the settings every rendering keeps (needs Go)
	$(HELM_TOOLS) scripts/helm-chart.sh test

test-slack-bot: slack-bot-install ## Run the Slack bot's Vitest suite
	$(SLACK_BOT) test

test-integration: ## Run integration tests on ZENTRI_TEST_DATABASE_URL, or on a throwaway Postgres container
	scripts/test-integration.sh

lint: lint-go lint-slack-bot lint-web lint-workflows lint-helm ## Run every linter

security-scan: ## Scan the git history for secrets, Go code for known vulnerabilities, and every pnpm project with pnpm audit (needs network)
	scripts/security-scan.sh

lint-workflows: ## Run actionlint, with shellcheck, on the GitHub Actions workflows
	go run github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION)

lint-helm: ## Run helm lint, and kubeconform on the chart's renderings for each supported Kubernetes version (needs Go and network)
	$(HELM_TOOLS) scripts/helm-chart.sh lint

lint-go: ## Run golangci-lint, shellcheck, the license-header check, the OpenShell policy check and the threat-model test check
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...
ifneq ($(SHELL_SCRIPTS),)
	shellcheck $(SHELL_SCRIPTS)
endif
	scripts/check-license-headers.sh
	scripts/check-openshell-policies.sh
	scripts/check-threat-model.py

lint-slack-bot: slack-bot-install ## Run ESLint, tsc and Prettier on the Slack bot
	$(SLACK_BOT) lint

slack-bot-install: ## Install the Slack bot's pinned dependencies (needs Node 22.19 or later and pnpm)
	$(SLACK_BOT) install --frozen-lockfile

build-web: web-install ## Build the site and the docs into web/*/dist; the docs build fails on a broken link
	$(SITE) build
	$(DOCS) build

test-web: build-web ## Run the web unit tests, then the smoke and WCAG 2.2 AA tests on the built sites (needs Google Chrome)
	$(SITE) test
	$(DOCS) test
	$(SITE) test:e2e
	$(DOCS) test:e2e

lint-web: web-install ## Run ESLint, astro check and Prettier on the site and the docs
	$(SITE) lint
	$(DOCS) lint

lighthouse: build-web ## Run Lighthouse CI on the built sites; every category must score 95 or more (needs Google Chrome)
	$(SITE) lighthouse
	$(DOCS) lighthouse

web-install: ## Install the site's and the docs' pinned dependencies (needs Node 22.23.4 or later and pnpm)
	$(SITE) install --frozen-lockfile
	$(DOCS) install --frozen-lockfile

docs-gen: ## Regenerate the docs reference pages from the code; go test fails while they are stale
	ZENTRI_UPDATE_REFERENCE=1 go test ./... -run '^TestReferenceDocs'

dev: ## Run Postgres and the coordinator with Docker Compose
	$(COMPOSE) up --build

e2e: ## Run the end-to-end tests (needs make build, Docker, git, curl, jq, openssl, python3 and Node 22.19 or later)
	scripts/e2e-m0.sh
	scripts/e2e-m1.sh
	scripts/e2e-m2.sh
	scripts/e2e-m3.sh
	scripts/e2e-m4.sh
	scripts/e2e-m5.sh
	scripts/e2e-m5b.sh
	scripts/e2e-quickstart.sh
	scripts/e2e-join.sh

# The accounts Worker (web/accounts). These rules add it to build, test, lint and clean.
ACCOUNTS := cd web/accounts && pnpm
.PHONY: accounts-install build-accounts test-accounts test-accounts-e2e lint-accounts clean-accounts
build: build-accounts
test: test-accounts
lint: lint-accounts
clean: clean-accounts

accounts-install: ## Install the accounts Worker's pinned dependencies (needs Node 22.18 or later and pnpm)
	$(ACCOUNTS) install --frozen-lockfile

build-accounts: accounts-install ## Bundle the accounts Worker into web/accounts/dist without deploying it
	$(ACCOUNTS) build

test-accounts: accounts-install ## Run the accounts Worker's unit tests and its Workers-runtime tests on a local D1
	$(ACCOUNTS) test

test-accounts-e2e: accounts-install ## Run the accounts Worker's Playwright test on wrangler dev (needs Chromium, and network for Turnstile)
	$(ACCOUNTS) e2e

lint-accounts: accounts-install ## Run ESLint, tsc and Prettier on the accounts Worker, and check its generated types match wrangler.jsonc
	$(ACCOUNTS) lint
	$(ACCOUNTS) types:check

clean-accounts:
	rm -rf web/accounts/dist

e2e-helm: build-go ## Install the Helm chart on a throwaway kind cluster and log in with zt (needs Docker, Go, curl, jq and openssl; not part of e2e)
	$(HELM_TOOLS) scripts/e2e-helm.sh

e2e-openshell: build-go ## Run the stub agent in a real OpenShell sandbox (needs Docker, Go, git, curl, jq and openssl; not part of e2e)
	LDFLAGS='$(LDFLAGS)' scripts/e2e-openshell.sh

sandbox-image: build-go ## Build the local OpenShell image for AGENT (claude-code, codex, opencode or stub; default stub)
	LDFLAGS='$(LDFLAGS)' scripts/build-sandbox-image.sh $(AGENT)

release-dry-run: ## Snapshot every release artifact into dist/, check and install it; publishes nothing
	GORELEASER_VERSION=$(GORELEASER_VERSION) SYFT_VERSION=$(SYFT_VERSION) scripts/release-dry-run.sh

demo: build-go ## Run the M4 collision scenario: two agents, one file, and the merge check
	scripts/e2e-m4.sh

demo-record: build-go ## Record make demo as web/docs/public/demo/collision.cast and .gif (needs asciinema and agg)
	scripts/demo-record.sh

clean: ## Remove build output
	rm -rf bin dist integrations/slack-bot/dist web/site/dist web/docs/dist
