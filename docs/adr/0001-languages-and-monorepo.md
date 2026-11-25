# 0001. Languages and monorepo layout

- Status: Accepted
- Date: 2026-11-24

## Context

Zentri ships four kinds of artifact:

- A coordinator that self-hosters run next to Postgres.
- A CLI that engineers install on macOS, Linux, and Windows.
- Web properties on Cloudflare: a marketing site, a docs site, and an accounts Worker.
- A Slack bot.

Self-hosting and CLI distribution reward a single static binary with no runtime to install. Cloudflare Workers, Astro, Starlight, and Slack Bolt are all JavaScript-first. The CLI and the coordinator share wire types, license verification, and path normalization, so they must share code.

Toolchain versions checked on 2026-11-24: Go 1.26.4 (local), Node 24.15 (local, CI pins 22 LTS), pnpm 11.1.1.

## Decision

1. Use **Go** for `server/` and `cli/`. Use **TypeScript** for `web/*` and `integrations/slack-bot`.
2. Use **one Go module** at the repository root, with the module path `zentri.dev/zentri`. The vanity path keeps import paths stable while the GitHub organization is still undecided. It requires `https://zentri.dev/zentri?go-get=1` to serve a `go-import` meta tag (tracked in `docs/plan/NEEDS.md`).
3. The minimum Go version is the one `go.mod` declares (1.25 when this ADR was written, forced by `pgx/v5`, and 1.26 since M2, see ADR-0005). This satisfies the "Go 1.23 or later" requirement.
4. Add a top-level `pkg/` directory to the layout. It holds code that both binaries import: `pkg/version` now, and later the API client, wire types, path normalization, and license verification. `server/internal/...` stays private to the coordinator.
5. Use **pnpm workspaces** for the TypeScript packages, starting in M5 (Slack bot) and M6 (web). Lint with ESLint and Prettier, and test with Vitest and Playwright.
6. A top-level `Makefile` is the single entry point: `make dev`, `make test`, `make lint`, `make e2e`, `make release-dry-run`. Tools that contributors would otherwise install by hand (golangci-lint, GoReleaser) run through pinned `go run` invocations.
7. Every source file carries an SPDX header. Files outside `ee/` use `Apache-2.0`. Files inside `ee/` use `LicenseRef-Zentri-Enterprise`. CI enforces the headers.

## Consequences

- `go install zentri.dev/zentri/cli/cmd/zentri@latest` works once the vanity path is served.
- The server and CLI version together, because they are one module. That matches how users upgrade them.
- Two toolchains in CI (Go and Node). The Node jobs skip themselves until their `package.json` exists.
- The `zt` alias is a symlink to `zentri`. The binary reads `argv[0]` to choose its displayed name.

## Alternatives considered

- **Two Go modules (`server/`, `cli/`) with a `go.work` file.** Rejected. Shared code would need a third module and version coordination, with no user benefit.
- **TypeScript everywhere (Node or Bun for the coordinator).** Rejected. Self-hosters would need a runtime, and a single-file CLI build in Bun or Deno is larger and less proven across five platforms.
- **Rust for the CLI and coordinator.** Rejected. Rust is a fine choice, but Go has a mature pgx, Cobra, MCP SDK, and GoReleaser path, and compiles faster for contributors.
- **Module path `github.com/<GITHUB_ORG>/zentri`.** Rejected for now. The organization name is still open, and every import would change when it is chosen.
