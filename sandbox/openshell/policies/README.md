# OpenShell policies

One policy template per agent, for OpenShell v0.1.10 ([ADR-0008](../../../docs/adr/0008-sandbox-launcher-and-merge-check.md) section 3.6). The templates are embedded in `zentri`. The `openshell` launcher renders the agent's template into a private temp file and passes it to `openshell sandbox create --policy`.

| File | Agent | Vendor hosts |
|---|---|---|
| `claude-code.yaml` | Claude Code 2.1.332 | `api.anthropic.com`, `claude.ai`, `claude.com`, `platform.claude.com` |
| `codex.yaml` | Codex CLI 0.172.0 | `api.openai.com`, `chatgpt.com` (`/backend-api/**` only), `auth.openai.com` |
| `opencode.yaml` | OpenCode v2.4.2 | `api.anthropic.com`, `api.openai.com` |
| `stub.yaml` | the scripted test agent | none |

## What every policy says

- Egress is denied unless a rule allows it. Every endpoint sets `protocol: rest` and `enforcement: enforce`, so OpenShell reads each request and blocks one that breaks a rule.
- The coordinator is allowed for `/usr/local/bin/zentri` only, on `/v1/**`, `/mcp`, and `GET /healthz`. The hooks, the MCP server, and the heartbeat are all that binary. `/metrics` is not allowed.
- Vendor hosts are allowed for the agent binary only, on port 443. A rule also covers the processes that the binary starts, so commands the agent runs can reach its vendor too.
- The git remote is allowed for `/usr/bin/git` only, for fetch and push of one repository over HTTPS. The rule is present only when a remote is configured. Without one, work comes home through `zt done`, which downloads a bundle.
- `/usr`, `/lib`, `/etc`, and `/opt` are read-only. `/sandbox`, `/tmp`, and `/var/lib/zentri` are read-write, and so are `/dev/pts` and `/dev/ptmx`, since tmux opens a pseudo-terminal for the agent. Landlock is a hard requirement, so a kernel without it fails the sandbox instead of running it unconfined.
- The workload runs as uid and gid 1000. OpenShell rejects root.

## Placeholders

| Placeholder | Becomes |
|---|---|
| `@COORDINATOR_HOST@`, `@COORDINATOR_PORT@` | the coordinator as the sandbox reaches it. A loopback URL becomes `host.openshell.internal`. |
| `@GIT_HOST@`, `@GIT_PORT@`, `@GIT_PATH@` | the HTTPS git remote, such as `github.com`, `443`, `/org/repo.git` |
| `# @GIT_BEGIN@` ... `# @GIT_END@` | kept when a git remote is configured, dropped otherwise |

`policies.go` renders them and refuses a host that is not a lowercase DNS name, a port out of range, and a git path with a glob or a `..` segment. `scripts/check-openshell-policies.sh` renders them with `sed`, so keep the two in step.

## Checks

`make lint` runs `scripts/check-openshell-policies.sh`. It renders each template with and without the git rule, and fails on an endpoint without `enforcement: enforce`, a placeholder left over, or a template without an SPDX header. When `openshell` is on `PATH`, or `OPENSHELL_BIN` names it, it also runs `openshell policy lint` on each rendered policy. That lint works offline.

## Known limits

- A `rest` endpoint refuses a WebSocket upgrade with 403. Codex then has to use its HTTP transport.
- Git over SSH is not allowed. A `tcp` endpoint cannot set `enforcement`, and this repo requires it on every endpoint.
- The vendor rules name `/usr/local/bin/<agent>` as a regular file. The images install the native binary there, because OpenShell matches the real path, not a symlink.

## Sources

Checked 2026-11-29.

- OpenShell policy schema and network rules: the v0.1.10 docs, `how-it-works/policies/schema` and `how-it-works/policies/network-rules`.
- Claude Code: https://code.claude.com/docs/en/network-config
- Codex: https://learn.chatgpt.com/docs/config-file/config-reference and https://learn.chatgpt.com/docs/agent-approvals-security
- OpenCode: https://raw.githubusercontent.com/anomalyco/opencode/v2.4.2/packages/core/src/models-dev.ts and https://raw.githubusercontent.com/anomalyco/opencode/v2.4.2/packages/cli/src/services/updater.ts
