# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Coordinator core (M1), designed in ADR-0005:
  - Embedded goose migrations for orgs, projects, users, user profiles, invites, tokens, sessions, file claims, notices, and the audit log. Schema and ERD in `docs/architecture/schema.md`.
  - `zentri-server serve`, `migrate up`, `audit verify`, and `version`. `-version` still works.
  - Token auth per ADR-0003: user, session, admin, and integration tokens stored as SHA-256 hashes, a bootstrap admin token printed once, one-time invites, token refresh and revoke, and a single `authorize()` table for every route. Tokens are redacted in logs.
  - Per-token and per-IP rate limits, and a 1 MiB request body limit.
  - Sessions with a state machine, heartbeats, and a sweeper that abandons silent sessions. Terminal states release claims and revoke the session token.
  - File claims with partial grant, a 30-minute TTL renewed by heartbeat, holder details on denial, `claim_conflict` notices to both sessions, and a per-session quota and rate limit.
  - `pkg/paths`, the path normalization shared by the CLI and the server.
  - A hash-chained, append-only audit log written in the same transaction as each change.
  - OpenAPI 3.1 spec at `server/internal/api/openapi.yaml`, with a test that keeps it in step with the router.
  - Prometheus metrics at `/metrics`, and OpenTelemetry traces when `OTEL_EXPORTER_OTLP_ENDPOINT` is set.
- Integration tests against real Postgres. `make test-integration` starts a throwaway container when `ZENTRI_TEST_DATABASE_URL` is unset.
- End-to-end test `scripts/e2e-m1.sh`. `make e2e` runs both end-to-end tests.
- ADR-0005: coordinator persistence, file claims, and the audit chain, with pinned dependency versions.

### Changed

- Compose runs a one-shot `migrate` service as the database owner, then serves as `zentri_coordinator`, a role without `DELETE` or `UPDATE` on the audit log. Set `ZENTRI_APP_DB_PASSWORD` in `deploy/.env`. A data volume created before this change needs `docker compose -f deploy/docker-compose.yml down -v` once.
- The coordinator image runs `serve` by default.

- `zentri` CLI, also installed as `zt`, with `--version` and `version`.
- `zentri-server` coordinator with `-version`, `/healthz`, and `/readyz`. `/readyz` reports ready only when Postgres answers.
- `deploy/docker-compose.yml` with Postgres 16 and pgvector, the coordinator, and an optional Ollama profile.
- Distroless, non-root container image for the coordinator (`server/Dockerfile`).
- `Makefile` targets for build, test, integration tests, lint, local dev, end-to-end test, and release dry run.
- End-to-end test `scripts/e2e-m0.sh`.
- CI workflows: lint, unit and integration tests, build, shellcheck, license headers, DCO, CodeQL, end-to-end, and a release dry run. Publishing stays off until the owner approves it.
- GoReleaser configuration for Linux, macOS, and Windows archives, checksums, SBOMs, and container images.
- Apache-2.0 `LICENSE` and `NOTICE`, and a draft `ee/LICENSE` that is not in force.
- `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md` (Contributor Covenant 2.1), `SECURITY.md`, and `GOVERNANCE.md`.
- ADR-0001 to ADR-0004: languages and monorepo layout, open-core boundary, auth model and tokens, and sandbox strategy.

[Unreleased]: https://github.com/zentri-repo/zentri/commits/main
