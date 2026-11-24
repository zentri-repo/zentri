# Roadmap

Status legend: `[x]` done and verified, `[~]` stubbed or partial (reason given), `[ ]` not started.

Each milestone ends with green CI, updated docs, updated `ROADMAP.md` and `NEEDS.md`, a demo note, and a commit.

## M0: Foundations (done)

Goal: a repository that builds, tests, lints, and runs `docker compose up`, with the core decisions written down.

- [x] Repository skeleton from the brief, plus `pkg/` for code shared by the CLI and server ([ADR-0001](../adr/0001-languages-and-monorepo.md))
- [x] `LICENSE` (Apache-2.0), `NOTICE`, `ee/LICENSE` placeholder (not in force)
- [x] Community files: `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, `GOVERNANCE.md`, `CHANGELOG.md`
- [x] `Makefile` targets: `build`, `test`, `test-integration`, `lint`, `dev`, `e2e`, `release-dry-run`, `demo`, `clean`
- [x] CI skeleton: `ci.yml`, `e2e.yml`, `release.yml` (dry run), `codeql.yml`, `dependabot.yml`, DCO check, license-header check, shellcheck
- [x] ADR-0001 languages and monorepo, ADR-0002 open-core boundary, ADR-0003 auth and tokens, ADR-0004 sandbox strategy (OpenShell v0.1.10)
- [x] `THREAT_MODEL.md` draft (STRIDE, each threat mapped to a mitigation, a test, and a milestone)
- [x] `deploy/docker-compose.yml`: Postgres 16 with pgvector, the coordinator, optional Ollama profile
- [x] `zentri --version`, `zt --version`, and `zentri-server -version`. The server also serves `/healthz` and `/readyz`.
- [x] End-to-end test `scripts/e2e-m0.sh`: compose up, `/readyz` ready, pgvector installed, binaries print versions
- [~] The CI step that builds the core with `ee/` removed (ADR-0002) lands with the first `ee/` code, since `ee/` holds no code yet.
- [~] Cosign keyless signing is configured but commented out until the owner approves publishing.
- [~] CI runs on GitHub. It has not run yet, because no remote exists (see `NEEDS.md`). Every CI job was run locally.

Demo: `make build e2e`. The e2e script needs a local Docker engine. A remote Docker context cannot see the bind-mounted init SQL or the `127.0.0.1` ports.

## M1: Coordinator core

- [ ] Schema and migrations (goose): orgs, projects, users, roles, profiles, sessions, file claims, notices, audit log, tokens. Mermaid ERD in docs.
- [ ] Token auth per ADR-0003, the `authorize()` function, rate limiting
- [ ] File claims: unique active write claim per (project, path) in the database, TTL, heartbeat renew, release, path normalization. Concurrency test.
- [ ] Sessions API and state machine
- [ ] Hash-chained audit log with a verify command
- [ ] OpenAPI 3.1 spec, validated in CI
- [ ] Prometheus `/metrics`, OpenTelemetry traces
- [ ] Integration tests against real Postgres (testcontainers)

## M2: Intent dedup

- [ ] `IntentExtractor` (OpenAI-compatible endpoint plus offline heuristics) and `Embedder` (OpenAI-compatible plus Ollama `nomic-embed-text`, plus an offline deterministic fallback)
- [ ] Matching (pgvector cosine, ticket ID, touched-area overlap), classification, per-project thresholds, calibration script
- [ ] Same-user and different-user rules, forks
- [ ] Atomic registration with a per-project advisory lock. Test: 20 parallel identical starts produce exactly one `new`.
- [ ] CLI: `zt login`, `zt start` with the `local-dev` launcher, `zt ls`, `zt attach`, `zt status`, `zt done`

## M3: MCP and agent adapters

- [ ] MCP server (Streamable HTTP plus stdio shim) with every tool, and notices piggybacked on each response
- [ ] Claude Code, Codex, and OpenCode kits, verified against each tool's current docs
- [ ] Git pre-commit hook
- [ ] Live overlap detection and the public symbol index (tree-sitter for TS, JS, Python, and Go, with a regex fallback)
- [ ] `zt upload`, terminal ergonomics kit

## M4: Sandboxing and enforcement

- [ ] `openshell` launcher (CLI first, Go SDK prototype), per-agent policies, session tokens, heartbeat
- [ ] GitHub check (App and Action)
- [ ] `zt doctor`
- [ ] Section 11 collision scenario passes in CI

## M5: Humans in the loop

- [ ] Questions, PRDs, ADRs, approvals, rephrasing by skill level, answer reuse, timeouts
- [ ] Slack bot
- [ ] Model router (optional)
- [ ] `zt stats` value metrics

## M6: Website, docs, registration

- [ ] Marketing site, docs site with generated references, accounts Worker, install scripts, release dry run, `DEPLOY.md`

## M7: Launch readiness

- [ ] Security review against the threat model, launch post, README demo GIF, v0.1.0 release candidate notes, owner checklist

## Known limitations and stubs

- `ee/LICENSE` is a placeholder. It is not in force until the owner approves the wording.
- Release publishing (GHCR, Homebrew, signatures) is configured but disabled until the owner approves.
- The `zentri.dev/zentri` vanity import path does not resolve until `zentri.dev` serves a `go-import` meta tag.
