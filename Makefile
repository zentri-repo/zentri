# SPDX-License-Identifier: Apache-2.0

GOLANGCI_LINT_VERSION := v2.15.0
GORELEASER_VERSION    := v2.20.3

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

SHELL_SCRIPTS := $(wildcard scripts/*.sh deploy/install/*.sh deploy/postgres/init/*.sh sandbox/openshell/images/*.sh) integrations/terminal/zt-paste integrations/terminal/test.sh integrations/github-check/check.sh
COMPOSE := docker compose -f deploy/docker-compose.yml

# The kit that make sandbox-image builds an image for.
AGENT ?= stub

.DEFAULT_GOAL := help
.PHONY: help build test test-integration lint dev e2e e2e-openshell sandbox-image release-dry-run demo clean

help: ## List targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-z0-9-]+:.*## / {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build bin/zentri, bin/zentri-server and the bin/zt symlink, and check they need no cgo
	$(GOBUILD) -o bin/zentri ./cli/cmd/zentri
	$(GOBUILD) -o bin/zentri-server ./server/cmd/zentri-server
	ln -sf zentri bin/zt
	scripts/check-cgo.sh

test: ## Run unit tests with the race detector, and the terminal kit's smoke test
	go test -race ./...
	sh integrations/terminal/test.sh

test-integration: ## Run integration tests on ZENTRI_TEST_DATABASE_URL, or on a throwaway Postgres container
	scripts/test-integration.sh

lint: ## Run golangci-lint, shellcheck, the license-header check and the OpenShell policy check
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...
ifneq ($(SHELL_SCRIPTS),)
	shellcheck $(SHELL_SCRIPTS)
endif
	scripts/check-license-headers.sh
	scripts/check-openshell-policies.sh

dev: ## Run Postgres and the coordinator with Docker Compose
	$(COMPOSE) up --build

e2e: ## Run the end-to-end tests (needs make build, Docker, git, curl, jq, openssl and python3)
	scripts/e2e-m0.sh
	scripts/e2e-m1.sh
	scripts/e2e-m2.sh
	scripts/e2e-m3.sh
	scripts/e2e-m4.sh
	scripts/e2e-m5.sh

e2e-openshell: build ## Run the stub agent in a real OpenShell sandbox (needs Docker, Go, git, curl, jq and openssl; not part of e2e)
	LDFLAGS='$(LDFLAGS)' scripts/e2e-openshell.sh

sandbox-image: build ## Build the local OpenShell image for AGENT (claude-code, codex, opencode or stub; default stub)
	LDFLAGS='$(LDFLAGS)' scripts/build-sandbox-image.sh $(AGENT)

release-dry-run: ## Build a GoReleaser snapshot into dist/ without publishing
	go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION) release --snapshot --clean

demo: build ## Run the M4 collision scenario: two agents, one file, and the merge check
	scripts/e2e-m4.sh

clean: ## Remove build output
	rm -rf bin dist
