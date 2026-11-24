# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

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

[Unreleased]: https://github.com/<GITHUB_ORG>/zentri/commits/main
