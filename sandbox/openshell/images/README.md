# OpenShell sandbox images

These are the images that the `openshell` launcher starts, one per kit
(ADR-0008, section 3.11). Each one is built locally and never published.

| Kit | Dockerfile | Agent | Image |
| --- | --- | --- | --- |
| `claude-code` | `Dockerfile.claude-code` | Claude Code 2.1.332 at `/usr/local/bin/claude` | `zentri-agent-claude-code:<tag>` |
| `codex` | `Dockerfile.codex` | Codex CLI 0.172.0 at `/usr/local/bin/codex` | `zentri-agent-codex:<tag>` |
| `opencode` | `Dockerfile.opencode` | OpenCode v2.4.2 at `/usr/local/bin/opencode` | `zentri-agent-opencode:<tag>` |
| `stub` | `Dockerfile.stub` | `zentri-stub-agent`, a script that needs no model | `zentri-agent-stub:<tag>` |

`<tag>` comes from the zentri version, so each zentri build starts the
images built with it. `zentri sandbox image KIT` prints the full name.

## Build

```sh
make sandbox-image AGENT=claude-code   # or codex, opencode, stub (the default)
```

`scripts/build-sandbox-image.sh` builds a Linux `zentri` for the Docker
engine's architecture (amd64 or arm64) into a fresh build context, copies
the Dockerfile there, and tags the image with that name. The vendor
Dockerfiles download the agent in a separate stage and check its sha256
against the value pinned in the Dockerfile, so `curl` does not reach the
final image. The stub image keeps `curl`, because the e2e test uses it to
show that egress to an unlisted host is denied.

## Test

```sh
make e2e-openshell
```

`scripts/e2e-openshell.sh` builds the stub image, runs a private OpenShell
gateway and a coordinator, and runs one stub session in a real sandbox
through `zt start --launcher openshell`. It downloads the OpenShell v0.1.10
CLI and gateway into `~/.cache/zentri/openshell/v0.1.10` and checks their
sha256 on every run. `OPENSHELL_BIN` and `OPENSHELL_GATEWAY_BIN` name other
binaries. The test removes the images it built when it ends, unless
`E2E_OPENSHELL_KEEP_IMAGES=1` is set. It is not part of `make e2e`.

On 2026-11-29 the three vendor images built on arm64 with Docker Desktop.
Each one ran as uid 1000, had its kit under `/etc` owned by root, had no
`curl`, and printed the pinned agent version. Since 2026-12-10 Claude Code has
run in a sandbox on macOS with an API key. Codex and OpenCode have not, and the
amd64 downloads have not been built.

## What every image holds

- The base `nvcr.io/nvidia/base/ubuntu:24.04`, pinned by digest. It is the
  OpenShell default image.
- `git`, `tmux` and `ca-certificates`.
- `zentri` at `/usr/local/bin/zentri`. The sandbox's main process is
  `zentri sandbox run`, and the hooks and the MCP server are `zentri` too.
- The kit, which `zentri kit render --target sandbox` writes as root under
  `/etc`, and the sandbox marker `/etc/zentri/sandbox`. The policy makes
  `/etc` read-only.
- `/var/lib/zentri`, mode `0700` and owned by uid 1000, for the session
  token file.
- `USER 1000:1000`. OpenShell runs the agent as uid 1000 whatever the
  image says.

The agent binaries are regular files, not symlinks, because a policy rule
names the binary by its real path.

The OpenCode image sets `OPENCODE_DISABLE_MODELS_FETCH=1` and
`OPENCODE_DISABLE_AUTOUPDATE=1` with `ENV`. The Claude Code kit sets
`CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` and `DISABLE_AUTOUPDATER=1` in
its managed settings, and the Codex kit turns off the update check in
`/etc/codex/config.toml`. An image `ENV` reaches the sandbox's main
process and so the agent, but not `openshell sandbox exec`.

## Pinned downloads

Checked 2026-11-29. Each Dockerfile pins the sha256 for amd64 and arm64.

| Agent | Download | Where the sums come from |
| --- | --- | --- |
| Claude Code | `https://downloads.claude.ai/claude-code-releases/2.1.332/{linux-x64,linux-arm64}/claude`, which [install.sh](https://claude.ai/install.sh) also reads | [manifest.json](https://downloads.claude.ai/claude-code-releases/2.1.332/manifest.json) |
| Codex CLI | `codex-{x86_64,aarch64}-unknown-linux-musl.tar.gz` | the asset digests of [rust-v0.172.0](https://github.com/openai/codex/releases/tag/rust-v0.172.0) |
| OpenCode | `opencode-{linux-x64,linux-arm64}.tar.gz` | the asset digests of [v2.4.2](https://github.com/anomalyco/opencode/releases/tag/v2.4.2) |

To move an agent to a new version, change its version and both sums in its
Dockerfile, its policy header in `../policies/`, and the agent row in
ADR-0007.
