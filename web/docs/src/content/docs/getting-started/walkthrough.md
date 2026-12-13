---
title: Two people, step by step
description: Run the coordinator yourself with Docker Compose, add a second person, and see each choice Zentri offers for a duplicate task.
sidebar:
  order: 4
---

The [quickstart](/getting-started/quickstart/) sets everything up with one command. This page does the same by hand, so you see each part. You run the coordinator with Docker Compose, log in as two people, start a task with Claude Code in your own repository, and watch Zentri catch the second person's duplicate before a second agent starts.

:::danger[local-dev is not sandboxed]
This page uses the `local-dev` launcher. It runs the agent directly on your machine with your user's permissions. There is no sandbox and no egress policy, so the agent can read and change anything you can and reach any host. Use it only with repositories and agents you trust. [Production setup](/getting-started/production/) covers the `openshell` launcher, which runs each agent in a sandbox.
:::

## Before you start

You need these on your machine:

| Tool | Version | Used for |
| --- | --- | --- |
| Docker with Compose v2 | any current | running Postgres and the coordinator |
| `git`, `curl` | `git` 2.31 or later | the install, and the worktrees `zt` makes |
| tmux | 3.2 or later | running the agent in a detached session |
| Claude Code (`claude`) | 2.1.295 or later | the agent, logged in with your own account |

Ports 8080 and 5432 on 127.0.0.1 must be free. If you ran `zt quickstart`, its coordinator holds port 8080 and your login, so run `zt quickstart delete` first. To use other ports, add `ZENTRI_PORT` and `POSTGRES_PORT` to `deploy/.env` in step 2.

Claude Code uses your own login. Zentri never sees your credential or your model traffic. To use another agent, pass `--agent "codex"` or any command to `zt start`. `zt` passes the task as the agent's last argument.

## 1. Install zt

On macOS or Linux:

```sh
curl -fsSL https://get.zentri.dev | sh
```

On macOS you can use Homebrew instead: `brew install --cask zentri-repo/tap/zentri`. On Windows, run `irm https://get.zentri.dev/install.ps1 | iex` in PowerShell. The `local-dev` launcher needs tmux, so on Windows follow this page inside WSL.

The installer checks the release's signature and checksum, then puts `zentri` and `zt`, two names for one program, in `~/.local/bin`. Check it with `zt --version`.

## 2. Start the coordinator

The Compose file is in the repository, so clone the release. Then point it at the published image and start it:

```sh
git clone --depth 1 --branch v0.2.0 https://github.com/zentri-repo/zentri.git
cd zentri
echo 'ZENTRI_IMAGE=ghcr.io/zentri-repo/zentri-server:0.2.0' > deploy/.env
docker compose -f deploy/docker-compose.yml up -d --no-build
```

This starts Postgres 16 with pgvector, applies the schema with a one-shot `migrate` service, then starts the coordinator. Every port binds to 127.0.0.1. The database passwords are development defaults.

## 3. Make yourself the admin

The first start prints a bootstrap admin token once, in the `server` output. Pipe that output into `zt admin bootstrap`. On this page you are `ana`:

```sh
docker compose -f deploy/docker-compose.yml logs server |
  zt admin bootstrap --server http://127.0.0.1:8080 --handle ana --project demo
```

```text
Logged in to http://127.0.0.1:8080 as @ana (admin).
Default project: demo
Saved your token to ~/.config/zentri/config.json (mode 0600).
Revoked the bootstrap token.
Your login lasts 90 days. Invite a second admin, so that one of you can always renew the other.
```

The command creates the admin `ana` and the project `demo`, logs you in, and revokes the bootstrap token. It saves your own token in the OS keychain, or in a `0600` config file where there is none. No `zt` command prints a token. Plain `http://` works only for a loopback host.

If it says it found no token, the coordinator is still starting. Run it again.

## 4. Check your setup

```sh
zt doctor
```

`zt doctor` checks the config, the token file modes, the coordinator, the token, git, tmux, each agent CLI, docker, and openshell. Each line says `ok`, `warn`, or `fail`, with a hint after a warning or a failure. Part of the output looks like this:

```text
ok    git          2.50.1 (want 2.31 or later)
warn  openshell    openshell is not on PATH; install openshell 0.1.10 or later; only the openshell launcher needs it
```

A missing `codex`, `opencode`, or `openshell` only warns. `zt doctor` exits 1 when a check fails. It takes `--json` for scripts.

## 5. Start a task as ana

Go to any git repository with at least one commit, and start a task:

```console
$ cd ~/src/myapp
$ zt start "ENG-101: add CSV export to the reports page"
INSECURE: local-dev runs the agent directly on this machine with your user's permissions. There is no sandbox and no egress policy, ...
Started session 8d918b06 for intent f4414369 (new).
  branch    zentri/eng-101-8d918b06
  worktree  ~/.local/share/zentri/worktrees/myapp/eng-101-8d918b06
Attach with: zt attach 8d918b06
```

`zt` registered the task as an intent, checked it against existing work, made a worktree on a new branch, and started `claude` in a detached tmux session. It also wrote the Claude Code kit into the worktree, so the agent claims each file before it edits it.

To watch the agent, run `zt attach 8d918b06`. A session ID is the full ID or its last 4 or more characters. `zt status` shows your sessions, the notices each agent has not read yet, and your own notices. `zt ls` lists the project's intents.

Claude Code asks whether you trust a folder the first time it opens it, and each worktree is a new folder. Until you answer, the agent waits at that prompt and does not start the task. Run `zt attach` and accept the prompt yourself. Zentri does not answer it for you.

## 6. Start the same task as ben

Invite a second engineer:

```console
$ zt users invite ben
Added ben (engineer).
Invite for ben: ztinv_...
Expires: Dec 12 22:18 (in 14m). It works once.

Send it to ben privately. They run this, and paste the invite on the page it opens:
  zt join --server http://127.0.0.1:8080 --project demo
With no browser at hand, they paste it into this command instead, then press Enter:
  zt login --server http://127.0.0.1:8080 --invite -
```

To play ben on the same machine, give him his own config and state with a shell function. Log him in, paste the invite code, and press Enter. Then start the same ticket:

```console
$ ben() { ZENTRI_CONFIG=~/.config/zentri-ben/config.json XDG_STATE_HOME=~/.local/state/zentri-ben "$@"; }
$ ben zt login --server http://127.0.0.1:8080 --project demo --invite -
$ ben zt start "ENG-101: add CSV export to the reports page" < /dev/null
This task matches existing work (active_duplicate).
  intent f4414369  active  @ana  score 1.00  ticket ENG-101  session 8d918b06
    eng 101 add csv export reports page
Choices:
  1) join_as_watcher  watch the owner's work; the owner is told (default)
  2) escalate         ask the project leads to decide
error: a decision is needed; rerun with --resolution set to one of join_as_watcher, escalate, or --yes to take join_as_watcher
$ echo $?
2
```

This is the first catch. No second agent started. Because the work belongs to another user, ben can watch it or escalate to the project's leads.

`< /dev/null` takes away the terminal. On a terminal, `zt start` asks instead, and Enter takes the default. Without one it exits 2, so a script passes `--resolution` or `--yes`. Take the default:

```console
$ ben zt start --yes "ENG-101: add CSV export to the reports page"
You now watch @ana's work on intent f4414369. @ana was notified.
```

## 7. See the choices for your own work

When ana repeats her own task, she gets four choices and no default:

```console
$ zt start "ENG-101: add CSV export to the reports page" < /dev/null
This task matches existing work (active_duplicate).
  intent f4414369  active  @ana (you)  score 1.00  ticket ENG-101  session 8d918b06
    eng 101 add csv export reports page
Choices:
  1) merge            join the matching work instead of starting new work
  2) queue            wait until the matching work ends
  3) run_anyway       start a separate session anyway
  4) fork             start a competing attempt next to it
error: a decision is needed; rerun with --resolution set to one of merge, queue, run_anyway, fork
```

In the first 5 seconds after a task starts, only `merge` and `queue` are offered, so a double press of Enter cannot start a second agent. [Intents and dedup](/concepts/intents-and-dedup/) explains each choice.

## 8. Finish the session

When the agent is done, end the session:

```sh
zt done 8d918b06
```

`zt done` stops the agent, deletes the session token, and keeps the worktree and the branch. It refuses while the worktree holds modified, staged, or untracked files. It lists them, changes nothing, and exits 3. Commit or remove them, then run it again.

`zt done --push` also pushes the branch to `origin` with your own git. `zt done --pr` pushes and opens a pull request on github.com. Without either flag, you push and open the pull request yourself.

A third start of ENG-101 after this matches the finished work as `already_done`.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Success |
| 1 | Error, or a failed `zt doctor` check |
| 2 | A decision is needed, such as a match that `zt start` could not resolve without a terminal |
| 3 | `zt done` refused because the session holds uncommitted work |

## Clean up

Stop the stack and keep its data:

```sh
docker compose -f deploy/docker-compose.yml down
```

To delete the database as well, add `-v`.

## Build from source

With Go 1.27 or later and `make`, you can build everything from a clone instead. `make build-go` builds `bin/zentri`, `bin/zt`, and `bin/zentri-server`. `make dev` builds the image and runs the stack in the foreground. Leave `ZENTRI_IMAGE` out of `deploy/.env` for that.

## Limitations

- `local-dev` is not sandboxed. See the warning at the top of this page.
- Matching runs offline by default. It catches the same ticket and near-identical wording, but no paraphrase. A reworded task starts a second agent. [Intents and dedup](/concepts/intents-and-dedup/) covers the optional LLM judge that catches some rewording.
- File claims work through the kits for `claude`, `codex`, and `opencode`. Any other agent command gets only the git hooks, which warn at commit time.
- This page does not set up the merge check. See [the GitHub check](/integrations/github-check/).
- The Compose defaults are for local development only. Do not expose this stack to a network as it is.

## Related pages

- [Starter projects and ideas](/getting-started/starter-projects/) has projects and tasks to try.
- [What Zentri is](/getting-started/) describes the parts you just ran.
- [Production setup](/getting-started/production/) runs Zentri for a team.
- [The three catches](/concepts/three-catches/) explains what each catch stops.
- [Two engineers, same task](/guides/two-engineers-same-task/) goes further with the duplicate catch.
- [Two sessions](/guides/two-sessions/) shows a refused edit between two sessions.
- [CLI reference](/reference/cli/) lists every `zt` command and flag.
- [Troubleshooting](/self-hosting/troubleshooting/) helps when a step fails.
