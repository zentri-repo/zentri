# zentri

**Run AI coding agents in parallel without stepping on each other's toes.**

Zentri is an open-source, self-hosted coordinator for teams that run many coding agents at once (Claude Code, Codex CLI, OpenCode, and others). It sits around unmodified agents and catches collisions at three points:

1. **Intent gateway.** `zt start "add CSV export"` compares the task against active, queued, and finished work before any agent runs. A duplicate offers to join the existing session instead of starting a new one.
2. **File claims.** Agents claim a file before they edit it. A second session that tries to edit the same file is refused, and the refusal says who holds it.
3. **Merge check.** A GitHub check fails a PR whose edits were never claimed, or that duplicates other work. `--no-verify` cannot skip it.

Each session runs in an [NVIDIA OpenShell](https://docs.nvidia.com/openshell/) sandbox with deny-by-default egress. Every user brings their own agent credentials. Zentri never proxies, stores, or resells model access.

> **Status: pre-alpha (milestone M1).** The coordinator core works over HTTP: users, invites, tokens, projects, sessions, file claims with conflict notices, and a hash-chained audit log. There is no `zt` workflow yet. Intent dedup, sandboxes, the merge check, and Slack land in M2 to M5. See [the roadmap](docs/plan/ROADMAP.md).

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

You need Go 1.26 or later, Docker with Compose v2, `make`, `curl`, and `jq`.

```sh
make build                 # builds bin/zentri, bin/zt, bin/zentri-server
bin/zt --version
make dev                   # Postgres 16 + pgvector, migrations, then the coordinator
```

The first start prints a bootstrap admin token, once, in the `server` output. It is not written to any log after that. Copy it into a shell variable in a second terminal:

```sh
ADMIN=zt_a_...             # the token from the server output
API=http://127.0.0.1:8080

curl -s $API/readyz
curl -s -H "Authorization: Bearer $ADMIN" $API/v1/me | jq

# A project, an engineer, and a one-time invite (valid for 15 minutes)
PROJECT=$(curl -s -H "Authorization: Bearer $ADMIN" -d '{"name":"demo"}' $API/v1/projects | jq -r .id)
ANA=$(curl -s -H "Authorization: Bearer $ADMIN" -d '{"handle":"ana","role":"engineer"}' $API/v1/users | jq -r .id)
CODE=$(curl -s -H "Authorization: Bearer $ADMIN" -X POST $API/v1/users/$ANA/invites | jq -r .code)
TOKEN=$(curl -s -d "{\"code\":\"$CODE\"}" $API/v1/auth/redeem | jq -r .token)

# A session claims files. A second session asking for the same file is told who holds it.
read -r SESSION SESSION_TOKEN < <(curl -s -H "Authorization: Bearer $TOKEN" -X POST \
  $API/v1/projects/$PROJECT/sessions | jq -r '.session.id + " " + .token')
curl -s -H "Authorization: Bearer $SESSION_TOKEN" -d '{"paths":["cmd/main.go"]}' \
  $API/v1/sessions/$SESSION/claims | jq

# Check the audit log's hash chain
docker compose -f deploy/docker-compose.yml run --rm --no-deps server audit verify
```

The API is described in [`server/internal/api/openapi.yaml`](server/internal/api/openapi.yaml), the schema in [`docs/architecture/schema.md`](docs/architecture/schema.md). Prometheus metrics are at `/metrics`. Set `OTEL_EXPORTER_OTLP_ENDPOINT` to export traces.

A data volume created before M1 lacks the coordinator's database role. Reset it once with `docker compose -f deploy/docker-compose.yml down -v`.

Tests:

```sh
make test                  # unit tests
make test-integration      # against ZENTRI_TEST_DATABASE_URL, or a throwaway Postgres container
make lint e2e              # e2e needs a local Docker engine
```

`ZENTRI_TEST_DATABASE_URL` must name a role that can create databases and roles. Each test creates its own database and drops it afterwards.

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
