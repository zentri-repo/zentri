# 0004. Sandbox strategy and OpenShell version

- Status: Accepted
- Date: 2026-11-24
- Targeted version: **NVIDIA OpenShell v0.1.10** (released 2026-11-24, Apache-2.0)

## Context

Every Zentri session runs an unmodified coding agent (Claude Code, Codex, or OpenCode) that can be prompt-injected through repository content or tickets. The agent must not reach the network freely, read other users' credentials, or create sessions that bypass the intent gateway.

Facts checked against the OpenShell docs on 2026-11-24:

- Releases ship about weekly. The repository moved to `github.com/ai-openshell/openshell`. ([releases](https://github.com/ai-openshell/openshell/releases), [support matrix](https://docs.nvidia.com/openshell/latest/about/support-matrix.md))
- Hosts: Linux (Debian and Ubuntu, amd64 and arm64) and macOS on Apple Silicon through Docker Desktop. WSL 2 is experimental and native Windows is not production-qualified. Runtimes: Docker 28 or later, Podman 5, MicroVM, or Kubernetes. A GPU is not required. ([installation](https://docs.nvidia.com/openshell/latest/about/installation.md))
- `openshell sandbox create --name --from <image> --upload <host>:<path> --policy <file> --provider <name> --env K=V` creates a sandbox. `sandbox exec`, `connect`, `upload`, `download`, `stop`, `start`, and `delete` manage it. `--no-keep` deletes the sandbox after its command exits. ([sandboxes](https://docs.nvidia.com/openshell/latest/how-it-works/sandboxes/overview.md))
- **There are no host bind mounts.** A workspace is copied in with `--upload` and copied out with `download`. `--upload` cannot be combined with a trailing command.
- Policies are YAML (`version: 1`) with `filesystem_policy`, `landlock`, `process`, `network_policies`, and `network_middlewares` sections. Network access is **denied by default**. Each network rule lists endpoints and the binaries allowed to reach them. ([schema](https://docs.nvidia.com/openshell/latest/how-it-works/policies/schema.md))
- **A rule's `enforcement` field defaults to `audit`**, which logs a violation but allows the request. Blocking needs `enforcement: enforce` on every rule.
- Network rules reload on a running sandbox with `openshell policy update` and `openshell policy set --wait`. Filesystem, Landlock, and process sections need a new sandbox. ([manage policies](https://docs.nvidia.com/openshell/latest/how-it-works/policies/manage-policies.md))
- Providers inject credentials as placeholders. The OpenShell proxy swaps in the real value only for requests that policy allows and that match the profile's endpoint binding. The gateway ships no built-in profiles. Example profiles (GitHub, Anthropic, OpenAI, and others) live in the OpenShell repository. ([providers](https://docs.nvidia.com/openshell/latest/how-it-works/providers/overview.md))
- No agent has first-class support. Each agent is a user-supplied image plus a provider profile.
- The gateway exposes gRPC, with official SDKs for Go (`github.com/ai-openshell/sdk-go`), Python, TypeScript, and Rust. There is no REST API.
- On the Docker runtime, supervisor networking defaults to `host`. Operators can choose `bridge`.

## Decision

1. **`internal/sandbox.Launcher` interface with two implementations.**
   - `openshell` is the production launcher.
   - `local-dev` creates a plain git worktree and a tmux session on the host. It gives **no isolation**. It prints an `INSECURE` banner on every start, and the coordinator records the launcher kind on the session row so `zt ls` and the GitHub check can show it.
2. **Drive OpenShell through its CLI first.** The `openshell` launcher shells out with an argument vector, never a shell string. It pins the minimum version through `openshell --version` and refuses older versions. In M4 we prototype the Go SDK against the CLI path and switch only if the SDK is stable. The CLI is the documented surface, and `--help` is its reference.
3. **Workspace flow (copy-in, push-out).** Because OpenShell has no bind mounts:
   1. The launcher creates a host worktree on a new branch `zentri/<ticket-or-slug>-<shortid>`.
   2. The launcher writes the agent kit, the MCP config, and the pre-commit hook into the worktree.
   3. `openshell sandbox create --upload <worktree>:/workspace` copies the worktree in.
   4. The agent commits inside the sandbox. The branch reaches the git remote through a push that the policy allows only to the configured remote host.
   5. `zt review` and `zt done` read the pushed branch. `openshell sandbox download` is the fallback for local-only remotes.

   The pushed branch is the source of truth, not the host worktree.
4. **Policies.** One template per agent lives in `sandbox/openshell/policies/<agent>.yaml`. Every network rule sets `enforcement: enforce` explicitly. CI runs a check that fails on any rule without it. The allowlist contains only these endpoints:
   - the agent's model endpoints,
   - the git remote host, for the `git` binary only,
   - the package registries that the project declares,
   - the coordinator URL.

   The process section runs the agent as a non-root user. The filesystem section grants read-write on `/workspace` and the agent's home, and read-only elsewhere. `openshell policy lint` runs in CI once the CLI is installable on the runner.
5. **Credentials.** Each user creates their own providers on the sandbox host with `openshell provider create --from-existing`. Zentri passes the provider *name* to `--provider`. Zentri never reads, stores, or proxies credential values. Subscription logins (Claude.ai, ChatGPT) happen inside the sandbox through the agent's own sign-in flow. The session token and coordinator URL are injected with `--env`.
6. **Session lifecycle.** Interactive sessions keep their sandbox until `zt done`. Slack and other non-interactive sessions use `--no-keep`. The launcher heartbeats to the coordinator every 60 seconds and renews claims. On `zt done` it deletes the sandbox and revokes the session token.
7. **Network approvals.** When an agent needs a new domain, it proposes a decision. On approval, the coordinator asks the launcher to run `openshell policy update <sandbox> --add-endpoint ... --wait`. No restart is needed in v0.1.10.
8. **Agent images.** We publish one image per agent (`zentri-agent-<agent>`), based on OpenShell's default Ubuntu 24.04 image plus the agent CLI, tmux, git, and the Zentri hook binaries. Publishing waits for owner approval. Until then, `make` builds the images locally.
9. **Hardening guidance.** The docs tell operators to choose `bridge` supervisor networking on Docker, and to run the coordinator on a separate host or container that sandboxes reach only through the policy allowlist.
10. **The coordinator is not sandboxed.** It holds shared state for every session. It runs as a non-root container with a read-only root filesystem.

## Consequences

- An agent cannot push to any remote except the configured one, and cannot reach unlisted hosts.
- Copy-in means a large repository costs an upload per session. We measure upload time in M4 and consider a shallow clone inside the sandbox if uploads are slow.
- Uploading the worktree also uploads the hooks and kit, so the agent can edit them. The pre-commit hook is advisory. The GitHub merge check is the real gate, and it cannot be skipped with `--no-verify`.
- Windows engineers run `zt` locally and attach to sandboxes on a Linux host over Tailscale SSH. Windows hosts cannot run the `openshell` launcher in v0.1.
- OpenShell ships weekly, so CI pins the version, and a Dependabot-style job bumps it.
- Persistent `/sandbox` storage (new in v0.1.10, Docker only) may let a subscription login survive sandbox restarts. We verify this in M4 before we document it.

## Alternatives considered

- **Plain Docker containers with our own egress proxy.** Rejected. We would rebuild Landlock, seccomp, credential placeholders, and L7 egress rules that OpenShell already ships.
- **gVisor or Firecracker directly.** Rejected for v0.1. Both give strong isolation but no policy or credential layer, and they add operating cost for self-hosters.
- **Go SDK from day one.** Deferred to an M4 prototype. The SDK is new, and the CLI is the surface the docs describe.
- **Clone inside the sandbox instead of uploading.** Kept as the fallback for large repositories. It needs git credentials inside the sandbox for reads, while upload does not.

## Amended 2026-11-30

Checked against the code at `1892786` before launch. [ADR-0008](0008-sandbox-launcher-and-merge-check.md) records how M4 built the launcher. Where this ADR and the code differ, the code is what ships:

- **Launcher kind.** No session column records it.
- **Workspace flow.** `openshell sandbox create` runs without `--upload`. The launcher uploads a git bundle to `/tmp/zentri/repo.bundle` and clones it into `/sandbox/<repo>`. On stop it downloads `/sandbox/.zentri-home.bundle` and fast-forwards the host branch, so commits come home through that bundle, not through a push (`pkg/launcher/openshell.go`).
- **Filesystem policy.** Read-write paths are `/sandbox`, `/tmp`, `/var/lib/zentri`, `/dev/pts`, and `/dev/ptmx` (`sandbox/openshell/policies/`). The policy check is `scripts/check-openshell-policies.sh`, which lints only when `openshell` is on `PATH`.
- **Session token.** Uploaded as a `0600` file, never passed with `--env` (see the ADR-0003 amendment).
- **Slack sessions and `--no-keep`.** Slack never starts sessions, and no code passes `--no-keep`.
- **Network approvals.** Not built. Nothing runs `openshell policy update --add-endpoint`.
