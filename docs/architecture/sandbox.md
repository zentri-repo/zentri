<!-- SPDX-License-Identifier: Apache-2.0 -->

# Sandbox sessions

How an `openshell` session runs, as of M5 slice A. The design is in [ADR-0008](../adr/0008-sandbox-launcher-and-merge-check.md), section 3, and the `zt done` refusal in [ADR-0009](../adr/0009-questions-decisions-approvals.md), section 11. The policies are in [`sandbox/openshell/policies`](../../sandbox/openshell/policies/README.md) and the images in [`sandbox/openshell/images`](../../sandbox/openshell/images/README.md).

## What the user runs

- An OpenShell v0.1.10 gateway, and the `openshell` CLI pointed at it. `ZENTRI_OPENSHELL` names another CLI binary. On native Linux, keep the Docker driver's default `supervisor_network_mode = "host"`, so the sandbox reaches a gateway and a coordinator on loopback. On Docker Desktop, `bridge` is the mode that ran.
- The image for the agent, built once with `make sandbox-image AGENT=claude-code` (or `codex`, `opencode`, `stub`). Nothing pulls or pushes it.
- Optional. OpenShell providers for the agent's credential, named in `ZENTRI_OPENSHELL_PROVIDERS`. The launcher passes `--no-auto-providers`, so no other provider is attached.

`zt start --launcher openshell` picks this launcher. So do `ZENTRI_LAUNCHER=openshell` and `"launcher": "openshell"` in the config. `local-dev` stays the default.

## Start

```text
zt start                                 host
  register intent and session            coordinator mints the session token
  write the token to a 0600 file         ~/.local/state/zentri/...
  launcher.OpenShell.Launch
    worktree and branch zentri/<slug>-<id8>, as local-dev
    git bundle create  refs/heads/<branch>
    render the kit's policy              coordinator host, optional origin rule
    openshell sandbox create --name zentri-<id8> --from zentri-agent-<kit>:<tag>
        --policy <file> --detach --no-tty --no-auto-providers [--provider P]...
        --env ZENTRI_SERVER --env ZENTRI_SESSION_ID --env ZENTRI_SESSION_TOKEN_FILE
        --env ZENTRI_WORKTREE --env ZENTRI_EDITS_FAIL_OPEN --env GIT_AUTHOR_* ...
        -- zentri sandbox run --session <id> -- <agent argv>
    openshell sandbox upload  bundle  -> /tmp/zentri/repo.bundle
                              prompt  -> /tmp/zentri/prompt
                              token   -> /var/lib/zentri/session.token
                              ready   -> /tmp/zentri/ready       last
```

1. The coordinator URL is rewritten when it is loopback. `http://127.0.0.1:8080` becomes `http://host.openshell.internal:8080`, which reaches the gateway host's loopback when the supervisor runs on the host network or on Docker Desktop's bridge. A native Linux gateway in bridge mode maps the name to the Docker bridge gateway instead, where a coordinator on loopback does not listen. The policy allows that host and port for `/usr/local/bin/zentri` only.
2. No `--env` value may look like a token. The launcher refuses one with `ErrTokenInSpec`, so the token reaches the sandbox only as an uploaded `0600` file.
3. The git identity comes from the host repository's `user.name` and `user.email`, as `GIT_AUTHOR_*` and `GIT_COMMITTER_*`. The sandbox has no git config of its own.
4. When `origin` is an HTTPS URL, the policy gets a rule that lets `/usr/bin/git` fetch and push that one repository. The clone in the sandbox has no remote, so a push needs the agent to add one and a provider that holds a credential.
5. A failed create or upload deletes the sandbox and the worktree it made.

## In the sandbox

`zentri sandbox run` is the sandbox's main process. OpenShell runs it as uid 1000 with Landlock, `NoNewPrivs`, and seccomp.

1. It refuses to run without the sandbox marker `/etc/zentri/sandbox`.
2. It waits up to 60 s for `/tmp/zentri/ready`.
3. It reads the token file, clones the session branch from the bundle into `/sandbox/<repo>`, removes the clone's remote, and writes `.zentri/` with its `.gitignore`, the uploads directory, and the git hooks.
4. It starts the heartbeat in its own goroutine, against `ZENTRI_SERVER`.
5. It starts the agent in a tmux session, in the clone, with the prompt as its last argument. The agent inherits the environment, including `ZENTRI_EDITS_FAIL_OPEN`.
6. When the agent exits, it bundles the branch to `/sandbox/.zentri-home.bundle`, writes the clone's `git status` to `/sandbox/.zentri-home.status` through a temporary name and a rename, and exits.

The kit is in the image, rendered as root under `/etc` by `zentri kit render --target sandbox`. The policy makes `/etc` read-only, so the agent cannot remove its hooks or its MCP server. In sandbox mode the hook takes `edits_fail_open` from `ZENTRI_EDITS_FAIL_OPEN` only, and never reads a state file the agent could write.

## While it runs

| Command | What it runs |
| --- | --- |
| `zt attach` | `openshell sandbox exec` with a TTY, into the agent's tmux session |
| `zt status` | `openshell sandbox get --output json`. Provisioning, Starting, and Ready count as alive |
| `zt upload FILE` | `openshell sandbox upload --no-git-ignore` of a private copy to `/sandbox/<repo>/.zentri/uploads/<name>` |

Hooks, the MCP server, and the heartbeat all run `/usr/local/bin/zentri`, the only binary the policy lets reach the coordinator.

## Done

```text
zt done
  launcher.OpenShell.Uncommitted           refuse (exit 3), changing nothing, while it lists a file
    agent still running?  openshell sandbox exec ... git status --porcelain=v1 -z --untracked-files=all
    agent exited?         openshell sandbox download /sandbox/.zentri-home.status, which zentri sandbox run wrote at exit
  coordinator marks the session done       the token stops working
  launcher.OpenShell.Stop
    agent still running?  openshell sandbox exec ... git bundle create /sandbox/.zentri-home.bundle
    openshell sandbox download  /sandbox/.zentri-home.bundle  -> private temp dir
    Lstat: a regular file, or fail
    git -c fetch.fsckObjects=true fetch --no-tags <bundle> refs/heads/<branch>
    git merge --ff-only FETCH_HEAD          in the host worktree
    openshell sandbox delete zentri-<id8>
  delete the host token and state files
```

When the bundle cannot come home, Stop keeps the sandbox and `zt done` keeps the local session, so a rerun of `zt done` tries again. `openshell sandbox delete` drops the work. Only commits come home. Since M5 slice A, `zt done` refuses before it ends anything while the sandbox holds a modified, staged, or untracked file. Once the agent has exited, nothing can commit there, so the refusal shows how to copy a file out, and that `zt done --discard` drops the uncommitted files with the sandbox after Stop brings the commits home. It asks first on a terminal, and `--yes` skips the question. A sandbox with no status file, such as one from an image built before M5, also stops `zt done`, which exits 1 rather than guess.

## Tests

- `pkg/launcher` runs the launcher against a fake `openshell`, built from the test binary, that records argv, env, and uploaded files.
- `scripts/e2e-openshell.sh` (`make e2e-openshell`) runs a real gateway, a coordinator, and one stub session in a real sandbox. It passed on macOS 15.7.9 arm64 with Docker Desktop 29.3.0 on 2026-11-29. `.github/workflows/openshell.yml` runs it on `ubuntu-latest`, where it passed in run [46319718637](https://github.com/zentri-repo/zentri/actions/runs/46319718637) with the supervisor on the host network.
- No automated test runs a vendor agent in a sandbox. By hand, Claude Code has run in one on macOS through the factory runner, with an API key. Codex and OpenCode have not.
