# zentri

**Run AI coding agents in parallel without stepping on each other's toes.**

Zentri is an open-source, self-hosted coordinator for teams that run many coding agents at once (Claude Code, Codex CLI, OpenCode, and others). It sits around unmodified agents and catches collisions at three points:

1. **Intent gateway.** `zt start "add CSV export"` compares the task against active, queued, and finished work before any agent runs. A duplicate offers to join the existing session instead of starting a new one.
2. **File claims.** Agents claim a file before they edit it. A second session that tries to edit the same file is refused, and the refusal says who holds it.
3. **Merge check.** A GitHub check fails a PR whose edits were never claimed, or that duplicates other work. `--no-verify` cannot skip it.

Each session runs in an [NVIDIA OpenShell](https://docs.nvidia.com/openshell/) sandbox with deny-by-default egress. Every user brings their own agent credentials. Zentri never proxies, stores, or resells model access.

> **Status: pre-alpha (milestone M0).** The repository builds and the coordinator answers health checks. Coordination features land in M1 to M5. See [the roadmap](docs/plan/ROADMAP.md).

## Architecture

```mermaid
flowchart TB
  Eng["Engineers: zt CLI over Tailscale SSH"] --> Coord
  PM["Non-technical users: Slack bot"] --> Coord
  GH["GitHub merge check"] --> Coord
  Coord["Coordinator (Go, HTTP + MCP)"] --- DB[("Postgres + pgvector")]
  Coord --> L["Sandbox launcher"]
  L --> S1["OpenShell sandbox: agent TUI in tmux, worktree at /workspace"]
  S1 -- "MCP tools + hooks, session token" --> Coord
```

## Quickstart (development)

You need Go 1.25 or later, Docker, and `make`.

```sh
make build                 # builds bin/zentri, bin/zt, bin/zentri-server
bin/zt --version
make dev                   # docker compose: Postgres 16 + pgvector + coordinator
curl -s localhost:8080/readyz
make test lint e2e
```

## Repository layout

| Path | What lives there |
| --- | --- |
| `server/` | Coordinator: HTTP API, MCP server, workers, migrations |
| `cli/` | The `zentri` CLI (installed as `zt` too) |
| `pkg/` | Go code shared by the CLI and the server |
| `adapters/` | Per-agent kits: Claude Code, Codex, OpenCode, generic MCP |
| `sandbox/openshell/policies/` | OpenShell policy templates per agent |
| `integrations/` | GitHub check, Slack bot, terminal helpers |
| `web/` | Marketing site, docs site, accounts Worker |
| `deploy/` | Docker Compose, install script, Helm chart |
| `docs/adr/` | Architecture decision records |
| `docs/plan/` | Roadmap, owner needs, threat model |
| `ee/` | Source-available enterprise features (see below) |

## License

Everything outside `ee/` is licensed under [Apache-2.0](LICENSE). Code in `ee/` uses the Zentri Enterprise License, which is a draft and not yet in force. [ADR-0002](docs/adr/0002-open-core-boundary.md) explains the boundary.

## Contributing and security

Read [CONTRIBUTING.md](CONTRIBUTING.md). Commits need a DCO `Signed-off-by` line. Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## Trademarks

Claude Code, Codex, OpenCode, Grok Build, OpenShell, Tailscale, Slack, and GitHub are trademarks of their owners. Zentri is not affiliated with or endorsed by them.
