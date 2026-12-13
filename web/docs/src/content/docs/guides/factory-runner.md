---
title: Running a factory runner
description: Set up a Linux VM that leases dispatched intents and runs each agent headless in OpenShell, then push the branch for a pull request.
sidebar:
  order: 13
---

A factory runner is a `zt runner run` process on a host your team runs. It leases intents that a lead or an engineer dispatched, runs the agent headless in an OpenShell sandbox, and pushes the branch from a second sandbox, so the GitHub App can open the pull request. The coordinator never connects to the runner: the runner pulls work over HTTPS. [ADR-0019](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0019-factory-runner.md) has the design.

This guide sets up one runner on a Linux VM. Admins register it, leads give it providers and limits, and engineers map their own providers.

:::caution[Few real runs so far]
Dispatched intents have run end to end on one host, macOS with Docker Desktop and OpenShell v0.1.10, between 2026-12-10 and 2026-12-12. Claude Code wrote a commit in its sandbox with an API key, the push sandbox pushed the branch to a test GitHub repository, and the GitHub App opened the pull request. No Linux VM has run it, and no host has run the systemd unit. Treat the first runs as a trial, on a test repository and a test API key.
:::

## Why a VM, not a pod

The runner starts Docker containers through the OpenShell gateway. In Kubernetes that needs a privileged pod or Docker in Docker, which gives the agent's sandbox a path to the node. So the Helm chart runs the coordinator only, and the runner gets a VM of its own. The [Kubernetes page](/self-hosting/kubernetes/#factory-runners) shows how to let the runner through the chart's network policy.

## The host

| Need | Why |
| --- | --- |
| Linux amd64, Debian or Ubuntu, 4 CPUs, 8 GB of memory, 50 GB of disk | One agent runs at a time. Clones, worktrees and images take the disk. |
| Docker Engine | The OpenShell gateway runs sandboxes as containers. |
| `openshell` CLI and a gateway, v0.1.10 or later | Keep the Docker driver's default `supervisor_network_mode = "host"`. See [Sandboxing](/concepts/sandboxing/#use-it). |
| `zt` and `git` | `zt runner run` is the runner. |
| The sandbox image, `zentri-agent-<kit>:<version>` | Built on the host with `make sandbox-image`, from the same version as `zt`. It is never pulled. |
| HTTPS to the coordinator, from the host and from its sandboxes | The runner leases and heartbeats; the agent's `zentri` hooks report from inside the sandbox. |
| HTTPS to the model API and to your git host | The sandbox policy allows only those hosts. |

Give the runner a host of its own. Whoever controls Docker on it controls the host, and the gateway holds your providers' credentials.

## 1. Build the image and check the host

From a checkout of the version you run:

```sh
make build-go
sudo install -m 0755 bin/zt /usr/local/bin/zt
make sandbox-image AGENT=claude-code
zt doctor
```

`zt doctor` warns when `openshell` is missing or older than 0.1.10, and when Docker is not running. Build one image per agent the runner runs: `claude-code`, `codex` or `opencode`.

## 2. Create the providers on the gateway

The gateway holds the credentials. Zentri stores only their names.

- **A model provider per person or per project.** Each engineer creates their own provider for their API key, or a lead creates a service provider for the project. Use `openshell provider create --from-existing`, as ADR-0004 describes. Subscriptions never run on a runner: a run always uses an API key.
- **One git provider** that can push to the project's repository, such as a fine-grained GitHub token with `contents: write` on that repository only. Create it from a profile that puts the token in `GITHUB_TOKEN` or `GH_TOKEN` for `github.com`, such as OpenShell's example `github` profile. The profile need not allow `git-receive-pack`: the runner's push policy allows it for the project's repository only.

Note the names. A provider name is 1 to 63 letters, digits, `.`, `_` or `-`, and starts with a letter or digit.

## 3. Register the runner

An admin registers it from their own machine. The token goes to a new file that only the admin can read, and is never printed.

```sh
zt runner register build-vm-1 \
  --project acme --agent claude \
  --provider anthropic-team --provider github-acme \
  --token-file ./runner.token
```

The command prints the runner's ID. Copy `runner.token` to the VM over SSH, and delete your copy.

## 4. Set the project's runner settings

A lead names the git provider, and, if the project pays for runs, a service provider with a daily cap:

```sh
zt runner settings set --project acme \
  --git-provider github-acme \
  --service claude=anthropic-team --daily-cap 10 --days 30
```

Without a git provider, every run ends `needs_human` with the branch kept on the runner. The service provider and any `--auto-trigger` expire after `--days`, at most 90.

An engineer who would rather pay for their own runs maps their own provider:

```sh
zt runner map build-vm-1 claude alice-anthropic
```

That provider must be one the runner reported (`zt runner ls`).

## 5. Install the runner on the VM

Make the runner's user, its clone, and its config. [`examples/runner`](https://github.com/zentri-repo/zentri/tree/main/examples/runner) has both files.

```sh
sudo useradd --system --create-home --home-dir /var/lib/zentri-runner zentri-runner
sudo install -d -o zentri-runner -m 0700 /srv/zentri/clones /etc/zentri
sudo -u zentri-runner git clone https://github.com/acme/acme.git /srv/zentri/clones/acme
sudo install -o zentri-runner -m 0600 runner.token /etc/zentri/runner.token
sudo install -o zentri-runner -m 0600 runner.json /etc/zentri/runner.json
```

`runner.json`:

```json
{
  "server": "https://zentri.example.com",
  "runner_id": "<the ID zt runner register printed>",
  "token_file": "/etc/zentri/runner.token",
  "projects": {
    "acme": "/srv/zentri/clones/acme"
  },
  "providers": ["anthropic-team", "github-acme"]
}
```

- `projects` maps a project's name or ID to its clone. The clone's `origin` must be an `https` URL with no user part: the push sandbox pushes only there.
- `providers` lists the names on this gateway. The runner reports them when it starts.
- `token_file` must be a file only its owner can read. `zt runner run` refuses any other.
- `agent_commands`, optional, names another binary per agent inside the sandbox.

Each run starts from the clone's `HEAD`, so keep the clone on the default branch. The runner does not fetch it for you; a timer that runs `git pull --ff-only` as the runner's user does.

Then install and start the unit:

```sh
sudo install -m 0644 zentri-runner.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now zentri-runner
journalctl -u zentri-runner -f
```

The runner's user drives the gateway with the `openshell` CLI, so set that CLI up for it once (`sudo -u zentri-runner openshell ...`) as you did for yourself. The unit runs as `zentri-runner`, restarts on failure, keeps worktrees under `/var/lib/zentri-runner/worktrees`, and may write nowhere else but the clones. If your gateway setup needs the Docker socket for the `openshell` CLI, add the user to the `docker` group.

## 6. Dispatch the first run

Only a queued intent can be dispatched: a request from Slack, one from a trigger, or work queued behind other work. Pick a small, safe one from `zt ls`, and dispatch it by the end of its ID:

```sh
zt ls
zt dispatch 3f9a1c2e
```

The runner puts a short brief before the intent's text. It tells the agent that no one watches the run, and that it must commit its work with `git commit -s` and must not push. Work the agent leaves uncommitted is not pushed, and a run with no commits ends `needs_human`.

In the runner's log, the run is leased, the sandbox starts, the agent works, and the branch comes home and is pushed. `zt runner ls` shows when the coordinator last saw the runner. When the run finishes, its owner gets `run_finished`, and, once the GitHub App opens the pull request, `run_pr_opened`.

With the [Slack bot](/integrations/slack-bot/), a request queued from Slack in a project that a runner serves reaches the leads with a **Dispatch** button. See [Requests from Slack](/guides/slack-requests/).

## Network

| From | To | Why |
| --- | --- | --- |
| The runner | The coordinator's URL, HTTPS | Lease, heartbeat, finish |
| The agent's sandbox | The coordinator's URL | The `zentri` hooks: claims, questions, decisions |
| The agent's sandbox | The model API, the git host for fetch | Allowed by the agent's policy |
| The push sandbox | The git host | `git-receive-pack` to `origin` only |

The policy allows the coordinator by the host and port in `server`. A loopback URL such as `http://127.0.0.1:8080` works only when the coordinator runs on the same VM; the launcher rewrites it to `host.openshell.internal`. Everywhere else, use the coordinator's public HTTPS name. If the coordinator runs in Kubernetes behind a network policy, let the VM's address in.

## Operate it

- **Logs.** `journalctl -u zentri-runner`. Each line names the run by the last 8 characters of its session ID.
- **The agent's terminal.** When the agent exits, the runner keeps what its terminal showed, up to the last 5,000 lines, in `$XDG_STATE_HOME/zentri/runs/run-<id>.log` (by default `~/.local/state/zentri/runs/`). Only the runner's user can read it. The agent wrote it, so treat it as untrusted text. Read it first when a run ends `needs_human` because the agent committed nothing. A run stopped at its deadline keeps no terminal.
- **One run at a time.** A runner leases one intent, heartbeats every 60 s, and stops the agent at the lease's deadline, 2 hours by default. A project runs at most 3 runs at once and 20 a day, across its runners.
- **A stuck run.** If the runner stops heartbeating for 3 minutes, the coordinator ends the session and releases its claims. Stopping the service (`systemctl stop`) reports the run under way as `failed`. A run whose branch could not come home keeps its sandbox and worktree for a person to look at; delete them with `openshell sandbox delete` and `git worktree remove` once you have.
- **Rotate the token.** There is no rotate command. Register a new runner, install its token and ID, restart the service, then retire the old one: `zt runner retire build-vm-1`. Retiring revokes the token at once.
- **Upgrade.** Stop the service, install the new `zt`, build the new sandbox image (`make sandbox-image`), and start it. The image tag follows the `zt` version, so an old image is never used by mistake; `docker image prune` removes it.
- **Cost.** Service runs stop at the daily cap and when the setting expires. The factory section of `zt stats` shows the runs and how they ended.

## What the first real run showed

- **Sandbox names.** OpenShell v0.1.10 caps a sandbox name at 19 characters. The runner names the agent's sandbox after its session and the push sandbox `<name>-p`, so `openshell sandbox list` shows both while a run pushes.
- **The push credential.** The gateway hands the push sandbox a placeholder in `GITHUB_TOKEN`, and resolves it only in a header git sends. The runner passes it with a Basic credential helper (user `x-access-token`). A Bearer header in `http.extraHeader` gets a 401 from GitHub. If a push fails with 401, check that the git provider's profile puts the token in `GITHUB_TOKEN` or `GH_TOKEN`.
- **The agent must commit.** Without the brief, a headless agent finished the change, asked whether to commit, and exited. Read the agent's terminal log when a run ends `needs_human` with no commits.
- **The agent's terminal log** ends with the agent's exit status. Read it before you look anywhere else.
- **Slack.** The bot answers `/zentri`, its buttons and the message shortcut only. A plain message or an @mention of the app does nothing. See [Requests from Slack](/guides/slack-requests/).

## What is not built

- No Linux VM has run a dispatched intent, and no host has run the systemd unit. Runs on macOS have.
- The runner does not fetch its clones, and runs one intent at a time.
- No runner pod or Helm values for the runner. The chart only lets it through the network policy.
- No published sandbox image: you build it yourself. The runner is part of the released `zt`.
