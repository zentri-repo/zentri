---
title: Production setup
description: Run Zentri for a team with Tailscale for the network, TLS in front of the coordinator, a safe first admin token, invites, and OpenShell sandboxes for the agents.
sidebar:
  order: 3
---

This page covers what changes when a team shares one coordinator. It assumes you ran the [quickstart](/getting-started/quickstart/) once. It covers the network, TLS, the first admin token, invites, project rules, sandboxes, and backups.

:::caution[Pre-1.0]
Zentri is pre-1.0, and no team outside the project has run it in production yet. The CLI and the coordinator image are released. The [Helm chart](/self-hosting/kubernetes/) and the sandbox images are not: you install the chart from a checkout and build the images yourself. Read [limitations](#limitations) before you rely on it.
:::

## What a team deployment looks like

```text
 engineer machines              coordinator host (Linux)
 +-------------+                +------------------------------------------+
 | zt          | -- tailnet --> | TLS (tailscale serve or a reverse proxy) |
 +-------------+    HTTPS       |   -> 127.0.0.1:8080 coordinator           |
                                |        -> Postgres 16 + pgvector          |
 GitHub merge check -- HTTPS -->|                                          |
                                | OpenShell gateway and sandboxes          |
                                |   agent -> coordinator on loopback       |
                                +------------------------------------------+
```

| Part | Where it runs | Reached over |
| --- | --- | --- |
| Coordinator and Postgres | One Linux host, with Docker Compose | 127.0.0.1 only. Compose binds every port to loopback. |
| TLS | The same host | The tailnet, on HTTPS |
| `zt` | Each engineer's machine, or the shared host over Tailscale SSH | HTTPS on the tailnet, or `http://127.0.0.1:8080` on the shared host |
| OpenShell gateway | The coordinator host | Local. The sandbox reaches the coordinator on the host's loopback. |
| Merge check | GitHub Actions, or a GitHub App | HTTPS to the coordinator |

The sandbox flow has run only with the coordinator on the gateway host's loopback. This layout keeps to that.

## Before you start

- A Linux host with Docker and Compose v2 for the coordinator.
- `zt` on that host and on each engineer's machine: `curl -fsSL https://get.zentri.dev | sh`, or `brew install --cask zentri-repo/tap/zentri`. The [quickstart](/getting-started/walkthrough/#1-install-zt) covers Windows.
- Tailscale on the coordinator host and on every machine that runs `zt`.
- An [OpenShell](https://docs.nvidia.com/openshell/) v0.1.10 gateway on the same host, if your agents run in sandboxes.
- For each engineer, their own agent account or API key. Every user brings their own agent credentials. Zentri never collects, proxies, stores, or resells model access or consumer subscription tokens. See [compliance](/compliance/).

## 1. Configure the stack

On the coordinator host, clone the release for its Compose file, and copy the example environment file:

```sh
git clone --depth 1 --branch v0.2.0 https://github.com/zentri-repo/zentri.git
cd zentri
cp deploy/.env.example deploy/.env
```

Then set these in `deploy/.env`:

| Variable | Why you change it |
| --- | --- |
| `ZENTRI_IMAGE` | Set it to `ghcr.io/zentri-repo/zentri-server:0.2.0`, the published image. The default builds one from source. |
| `POSTGRES_PASSWORD` | The Postgres superuser password. The default is for development only. |
| `ZENTRI_APP_DB_PASSWORD` | The password of `zentri_coordinator`, the role the coordinator serves with. It is read only when the data volume is first created, so set it before the first start. |
| `ZENTRI_PORT`, `POSTGRES_PORT` | The host ports on 127.0.0.1, if 8080 or 5432 are taken. |

`deploy/.env` is ignored by git. Never commit it. Then start the stack in the background:

```sh
docker compose -f deploy/docker-compose.yml up -d --no-build
```

The one-shot `migrate` service applies the schema as the database owner. The coordinator then serves as `zentri_coordinator` with `serve --no-migrate`. Its container runs as `nonroot`, with a read-only root filesystem, every capability dropped, and `no-new-privileges`. Check it with `curl -s http://127.0.0.1:8080/readyz`.

[Docker Compose](/self-hosting/docker-compose/) covers every service and setting. [Server CLI](/reference/server-cli/) and [environment](/reference/environment/) list the flags and variables.

## 2. Put TLS in front of the coordinator

The coordinator does not serve TLS. `zt` refuses a server URL that is not `https://`, unless the host is loopback (`127.0.0.0/8`, `::1`, or `localhost`). The merge check has the same rule for its `ZENTRI_URL`. So every client that is not on the coordinator host needs TLS in front of the coordinator.

Pick one:

- **`tailscale serve`.** Tailscale serves HTTPS on the tailnet with a certificate for the host's MagicDNS name, and forwards to `127.0.0.1:8080`. Nothing listens on a public interface. See [Tailscale](/integrations/tailscale/), and Tailscale's own documentation for the command on your version. This is a Tailscale feature. Zentri's tests do not cover it.
- **A reverse proxy** with your own certificate, forwarding to `127.0.0.1:8080`.
- **No TLS, shared host.** Engineers connect to the coordinator host with Tailscale SSH and run `zt` there, with `--server http://127.0.0.1:8080`.

Use Tailscale's access controls to decide who can reach the coordinator's HTTPS port.

:::caution[Behind a proxy]
The coordinator reads the client address from the TCP connection. It does not trust forwarded headers, because it expects no proxy in front of it. Behind `tailscale serve` or a reverse proxy, every request seems to come from the proxy. The anonymous rate limit, 5 requests a second with a burst of 20 per client address, then applies to all clients together. It covers requests without a token and failed logins.

`/metrics` is open without a token only when the coordinator listens on a loopback address, such as `--addr 127.0.0.1:8080`. Compose listens on `:8080` inside the container, so `/metrics` needs a token there. If you run the binary on loopback behind a proxy, block `/metrics` at the proxy.
:::

## 3. Create the first admin

On its first start with no admin, the coordinator creates the `default` org, a user named `admin`, and an admin token labeled `bootstrap`. That token has no expiry. Treat it as temporary. `zt admin bootstrap` uses it once to create your own admin, logs you in, and revokes it.

Run this on the coordinator host, with your own handle and the name of your first project:

```sh
docker compose -f deploy/docker-compose.yml logs server |
  zt admin bootstrap --server http://127.0.0.1:8080 --handle alex --project web
```

The token goes from the log to `zt` and is never on your screen or in your shell history. The command is safe to run again if it stops halfway. The `admin` user stays, with no working token. A restart does not make a new bootstrap token, because an admin exists.

To use `zt` as the admin on your own machine too, create an invite for yourself with `zt users invite alex` on the host, and log in with it as in [step 4](#4-invite-your-team).

:::caution
The coordinator prints the token to its standard output once, and never through its structured log. With Compose, that output stays in the container's log, so anyone who can read Docker's logs on the host can read the token until you revoke it. Run `zt admin bootstrap` right after the first start, or use a file.
:::

**From a file.** To keep the token out of Docker's log, set `ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE` before the first start to a file that holds one admin token, `zt_a_` followed by 43 characters from `0-9`, `A-Z`, and `a-z`. The coordinator then prints nothing. You can make one like this:

```sh
umask 077
printf 'zt_a_%s\n' "$(LC_ALL=C tr -dc '0-9A-Za-z' < /dev/urandom | head -c 43)" > ~/zentri-bootstrap-token
```

Set `ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE=/run/secrets/zentri-bootstrap-token` in `deploy/.env`, and mount the file in a Compose override file. This override is an example. The repository does not ship one.

```yaml
# deploy/docker-compose.override.yml
services:
  server:
    volumes:
      - /home/you/zentri-bootstrap-token:/run/secrets/zentri-bootstrap-token:ro
```

Start with both files, `-f deploy/docker-compose.yml -f deploy/docker-compose.override.yml`. The container's `nonroot` user must be able to read the file. Then hand the same file to `zt`, and delete it:

```sh
zt admin bootstrap --server http://127.0.0.1:8080 --handle alex --project web < ~/zentri-bootstrap-token
rm ~/zentri-bootstrap-token
```

Remove the variable and the mount from your Compose files afterwards. Once an admin exists, the coordinator ignores the file and logs a warning.

## 4. Invite your team

Only an admin can invite people. Add each person with a role:

```sh
zt users invite ana --role engineer
zt users invite sam --role admin
```

Each command adds the user and prints an invite code. For someone who already exists, it prints a new code and leaves their role alone. `zt users ls` lists everyone. Invite a second admin early: a login lasts 90 days, only an admin can renew it, and there is no recovery command for an org whose admins are all locked out.

Roles rank from lowest to highest. Each role can do what the roles below it can, and more:

| Role | Adds |
| --- | --- |
| `viewer` | Read projects, sessions, claims, and intents |
| `requester` | Ask for work, which is registered as queued, and answer questions, for example from Slack |
| `engineer` | Start and run agent sessions |
| `lead` | Create projects, change project rules, list users, and review high-risk decisions that someone else proposed |
| `admin` | Create users, invites, and integration tokens, and revoke any token |

A user may also get a `skill_level` of `plain` or `technical`. It sets how agents' questions read for them. See [roles and skill levels](/concepts/roles-and-skill-levels/).

Send each invite code to its person over a private channel. It works once and expires after 15 minutes, so create it when the person is ready. They run this in a terminal, paste the code on the page that opens, and authorize the computer:

```sh
zt join --server https://zentri.your-tailnet.ts.net --project web
zt doctor
```

Commit a `zentri/project.json` to the repository and the command is only `zt join`. See [Join a project](/guides/join-a-project/), which also covers joining over SSH. With no browser at all, `zt login --server https://zentri.your-tailnet.ts.net --project web --invite -` takes the code in the terminal.

The user token lasts 90 days. There is no renewal, so after that the person logs in again with a new invite from `zt users invite`. Anyone can revoke their own token with `POST /v1/tokens/{token_id}/revoke`. An admin can revoke any token in the org. The [HTTP API reference](/reference/http-api/) lists every endpoint.

## 5. Set project rules

`zt admin bootstrap --project` made the first project. A lead or an admin creates more. A name is lowercase letters, digits, and hyphens.

```sh
zt projects create api
zt projects ls
```

| Setting | Default | Effect |
| --- | --- | --- |
| `edits_fail_open` | `false` | When the coordinator cannot be reached, edits are refused after 8 seconds. Create the project with `--edits-fail-open` to let them go ahead. A lead changes it later with `PATCH /v1/projects/{project_id}`. |
| `case_insensitive_paths` | `false` | Folds path case before comparing claims, for repositories on case-insensitive filesystems. Set it with `--case-insensitive-paths` when you create the project. It cannot change later. |

Keep `edits_fail_open` off unless an outage would cost more than a collision. Each change is audited.

## 6. Run agents in sandboxes

The `local-dev` launcher is not sandboxed. For a team, run agents with the `openshell` launcher. Each session then runs in an OpenShell sandbox with deny-by-default egress. Only `zentri` reaches the coordinator, only the agent and the commands it starts reach its vendor's hosts, and only `git` reaches `origin`.

1. Run an OpenShell v0.1.10 gateway and point the `openshell` CLI at it. On native Linux, keep the Docker driver's default `supervisor_network_mode = "host"`, so the sandbox reaches the coordinator on loopback.
2. Build the image for your agent once:

   ```sh
   make sandbox-image AGENT=claude-code     # or codex, opencode
   ```

3. Create an OpenShell provider that holds the engineer's own credential, on the gateway. Name it in `ZENTRI_OPENSHELL_PROVIDERS`, comma-separated. The launcher passes `--no-auto-providers`, so no other provider is attached.
4. Make `openshell` the default launcher, with `ZENTRI_LAUNCHER=openshell` or `"launcher": "openshell"` in the `zt` config, or pass `--launcher openshell` to `zt start`.

```sh
export ZENTRI_OPENSHELL_PROVIDERS=anthropic-alex
zt start --launcher openshell "ENG-101: add CSV export to the reports page"
```

`zt doctor` warns when `openshell` is missing or older than 0.1.10. [Sandboxing](/concepts/sandboxing/) explains the flow, and [OpenShell policies](/guides/openshell-policies/) the egress rules.

## 7. Turn on the merge check

The merge check is the gate that `git commit --no-verify` cannot skip. An admin creates an integration token for it, in a new `0600` file:

```sh
zt admin integration-token github-check --scope checks:read --out ~/zentri-check-token
```

Branch protection must require the check, or a failing verdict does not block a merge. The check reaches the coordinator over HTTPS, so its runner must be able to reach your tailnet address. See [the GitHub check](/integrations/github-check/).

## 8. Back up and verify

Back up the Postgres volume. It holds every user, token hash, intent, claim, decision, and the audit log. See [backups](/guides/backups/) and [upgrades](/self-hosting/upgrades/).

To check the audit log's hash chain:

```sh
docker compose -f deploy/docker-compose.yml run --rm --no-deps server audit verify
```

## Optional parts

- **Models for intent matching.** The default matching runs offline. A local or OpenAI-compatible model catches some reworded duplicates. Keys and the data key are read from files, mounted the same way as the bootstrap token. See [intents and dedup](/concepts/intents-and-dedup/) and [calibrating dedup](/guides/calibrating-dedup/).
- **Slack.** See the [Slack bot](/integrations/slack-bot/).
- **Metrics and traces.** `/metrics` needs an admin token or an integration token with `metrics:read`. Set `OTEL_EXPORTER_OTLP_ENDPOINT` to export traces. See [observability](/self-hosting/observability/).

## Limitations

- The Helm chart in `deploy/helm/zentri` is not published. It installs from a checkout and has run only on a local kind cluster. See [Kubernetes](/self-hosting/kubernetes/).
- The coordinator serves no TLS and trusts no forwarded headers. See [step 2](#2-put-tls-in-front-of-the-coordinator).
- Claude Code has run in a sandbox on macOS with Docker Desktop, with an API key. On Linux only a stub agent has, on GitHub's `ubuntu-latest`. A subscription sign-in inside a sandbox is untested, and Codex and OpenCode have never run in one.
- The sandbox flow has run only with the coordinator on the gateway host's loopback. ADR-0004 recommends bridge networking and a coordinator on a separate host. That layout has not run.
- ADR-0004 rules out the `openshell` launcher on Windows hosts in v0.1. A Windows engineer attaches to sandboxes on a Linux host over Tailscale SSH.
- There is no user token renewal and no way to delete a user.
- The merge check supports GitHub only.
- [Hardening](/self-hosting/hardening/) lists more steps for an exposed host.

## Related pages

- [Quickstart](/getting-started/quickstart/) runs everything on one machine first.
- [Why the coordinator is not sandboxed](/concepts/coordinator-not-sandboxed/) explains the trust boundary.
- [Sandboxing](/concepts/sandboxing/) covers the `openshell` launcher.
- [Roles and skill levels](/concepts/roles-and-skill-levels/) covers what each role may do.
- [Tailscale](/integrations/tailscale/) covers the network.
- [Troubleshooting](/self-hosting/troubleshooting/) helps when a step fails.
- [Configuration](/reference/configuration/) and [environment](/reference/environment/) list every setting.
