---
title: Docker Compose
description: Run Postgres and the coordinator with the Compose file in deploy/, read the first admin token, and put TLS in front.
sidebar:
  order: 2
---

`deploy/docker-compose.yml` runs Postgres and the coordinator on one machine. It is written for local development and evaluation. This page explains what it runs, which settings to change before anyone else can reach it, and how to put TLS in front of it.

:::caution
The Compose defaults are for local development only. The database passwords are `zentri-dev-only` and `zentri-app-dev-only`. Set your own in `deploy/.env` before the first start.
:::

## What it runs

The Compose project is named `zentri`. It has four services:

| Service | Image | What it does |
| --- | --- | --- |
| `postgres` | `pgvector/pgvector:pg16` | The database. It creates the `vector` and `pg_trgm` extensions and the coordinator role the first time its volume is made. |
| `migrate` | `ZENTRI_IMAGE`: the published `ghcr.io/zentri-repo/zentri-server`, or `zentri-server:dev` built from `server/Dockerfile` | Runs `zentri-server migrate up` as the database owner once, then exits. |
| `server` | The same image | Runs `zentri-server serve --no-migrate` as `zentri_coordinator`. |
| `ollama` | `ollama/ollama:0.40.21` | Optional local models. Starts only with `--profile ollama`. |

They start in this order:

```text
postgres (healthy) -> migrate (exits 0) -> server
```

The `migrate` and `server` containers run as the image's `nonroot` user, with a read-only root file system, every Linux capability dropped, and `no-new-privileges`. See [Security hardening](/self-hosting/hardening/#the-container).

### Ports

Every port is published on `127.0.0.1` only, so nothing outside the machine can reach it.

| Variable | Default | Service |
| --- | --- | --- |
| `ZENTRI_PORT` | 8080 | `server` |
| `POSTGRES_PORT` | 5432 | `postgres` |
| `OLLAMA_PORT` | 11434 | `ollama` |

### Volumes

| Volume | Mounted at | Holds |
| --- | --- | --- |
| `postgres-data` | `/var/lib/postgresql/data` | Every row Zentri stores. |
| `ollama-data` | `/root/.ollama` | Pulled models. |

`deploy/postgres/init` is mounted read-only at `/docker-entrypoint-initdb.d`. Postgres runs those scripts only when `postgres-data` is empty.

## Set it up

You need Docker with Compose v2 and a checkout of the release you want to run. Run every command from the repository root.

```sh
git clone --depth 1 --branch v0.2.0 https://github.com/zentri-repo/zentri.git
cd zentri
```

1. Copy the example settings. `deploy/.env` is git-ignored.

   ```sh
   cp deploy/.env.example deploy/.env
   ```

2. Set `ZENTRI_IMAGE` in `deploy/.env` to the published image of the same release. It runs on amd64 and arm64.

   ```sh
   ZENTRI_IMAGE=ghcr.io/zentri-repo/zentri-server:0.2.0
   ```

3. Replace both passwords in `deploy/.env`. This makes a random one:

   ```sh
   openssl rand -hex 24
   ```

   | Variable | Used for |
   | --- | --- |
   | `POSTGRES_PASSWORD` | The owner role. `migrate` connects with it. |
   | `ZENTRI_APP_DB_PASSWORD` | `zentri_coordinator`. `server` connects with it. |

   Postgres reads both only when it first creates `postgres-data`. To change one later, change it in Postgres with `ALTER ROLE` too.

4. Set the other variables you need. Each one in `deploy/.env.example` has a comment. The table below lists them. See [the environment reference](/reference/environment/) for the full list.

### Settings in deploy/.env

| Variable | Default | What it does |
| --- | --- | --- |
| `POSTGRES_USER`, `POSTGRES_DB` | `zentri` | The owner role and the database name. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Empty, tracing off | An OTLP/HTTP endpoint for traces. See [Observability](/self-hosting/observability/#traces). |
| `ZENTRI_EMBEDDER` | `hash` | `hash` (offline), `ollama`, or `openai`. |
| `ZENTRI_EMBED_BASE_URL`, `ZENTRI_EMBED_MODEL` | Empty | Where the embedder runs and which model. |
| `ZENTRI_LLM_BASE_URL`, `ZENTRI_LLM_MODEL` | Empty, no LLM | An OpenAI-compatible URL ending in `/v1`. Every task prompt is sent to it. |
| `ZENTRI_LLM_STEPS` | `judge` | Any of `judge`, `extract` and `phrase`, comma separated. |
| `ZENTRI_LLM_RESPONSE_FORMAT` | `json_schema` | Or `json_object`. |
| `ZENTRI_LLM_REASONING_EFFORT` | Empty | Sent as `reasoning_effort`. `none` turns off a thinking model's reasoning. |
| `ZENTRI_MODEL_TIMEOUT` | `5s` | The limit for each model call. |
| `ZENTRI_EMBED_API_KEY_FILE`, `ZENTRI_LLM_API_KEY_FILE` | Empty | Paths inside the container to files that hold API keys. |
| `ZENTRI_DATA_KEY_FILE` | Empty | Path inside the container to the key that encrypts raw prompts. The LLM judge runs only with it. |
| `ZENTRI_SLACK_RETRY_BASE` | `10s` | The first retry delay of a Slack delivery. It doubles up to 15m. |
| `ZENTRI_IMAGE` | `zentri-server:dev` | The coordinator image. Use a published one with `up --no-build`. With the default, Compose builds it from the checkout. |
| `ZENTRI_VERSION`, `ZENTRI_COMMIT`, `ZENTRI_DATE` | `dev`, `none`, `unknown` | Build details stamped into a binary you build. |

### Secret files

API keys, the data key and the bootstrap token are read from files, never from variables. Keep the files outside the repository and mount each one read-only with a second Compose file. `deploy/docker-compose.yml` passes the variables through, but mounts no files.

```yaml
# deploy/compose.secrets.yml. It holds paths, not secrets.
services:
  server:
    environment:
      ZENTRI_DATA_KEY_FILE: /run/secrets/zentri-data-key
      ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE: /run/secrets/zentri-admin-token
    volumes:
      - /etc/zentri/data-key:/run/secrets/zentri-data-key:ro
      - /etc/zentri/admin-token:/run/secrets/zentri-admin-token:ro
```

Make the data key with:

```sh
openssl rand -hex 32 > /etc/zentri/data-key
```

The server runs as the image's `nonroot` user, so that user must be able to read each file. On Linux, give the files to user ID 65532 with mode `0400`.

When you use a second file, name both files on every command. With `-f`, Compose loads only the files you name.

```sh
docker compose -f deploy/docker-compose.yml \
  -f deploy/compose.secrets.yml up -d --no-build
```

## First start

```sh
docker compose -f deploy/docker-compose.yml up -d --no-build
```

`--no-build` makes Compose pull the published image. To run the checkout instead, leave `ZENTRI_IMAGE` at its default and use `up -d --build`, or `make dev` to stay in the foreground.

On its first start, the coordinator creates an org named `default`, a user named `admin`, and an admin token. Unless you set `ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE`, it generates the token and prints it once to standard output. Pipe it into `zt admin bootstrap`, which creates your own admin, logs you in, and revokes the token:

```sh
docker compose -f deploy/docker-compose.yml logs server |
  zt admin bootstrap --server http://127.0.0.1:8080 --handle alex --project web
```

The coordinator keeps only the token's hash and never prints it again. It prints a token only on the start that creates the admin user. Later starts skip the step.

:::caution
Docker keeps the container's output until the container is removed. Anyone who can run `docker compose logs` on the host can read the token until it is revoked. To keep it out of the output, write the token to a file first and set `ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE`. The file must hold one `zt_a_` token: `zt_a_` and 43 letters and digits.
:::

The bootstrap token has every scope and no expiry. See [Security hardening](/self-hosting/hardening/#the-bootstrap-token).

## Check that it runs

The `postgres` service has a health check, so `docker compose ps` shows it as healthy. The `server` image has no shell, so the `server` service has no Docker health check. Probe it from the host:

```sh
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
```

```json
{"status":"ok"}
{"status":"ready"}
```

`/healthz` answers while the process runs. `/readyz` also pings Postgres, and answers 503 with `{"status":"unavailable","reason":"database unreachable"}` when it cannot reach it. See [Observability](/self-hosting/observability/#health-checks).

The server logs one line when it is ready to take requests:

```json wrap
{"time":"...","level":"INFO","msg":"listening","addr":":8080","version":"dev","tracing":false,"embedding_model":"hash-v1","llm":false}
```

The values differ with your settings.

## Put TLS in front

The coordinator serves plain HTTP. `zt` accepts plain HTTP only for a loopback host, so engineers on other machines need HTTPS. Pick one:

- **Tailscale.** Serve the coordinator on your tailnet with HTTPS. Nothing is exposed to the internet. See [Tailscale](/integrations/tailscale/).
- **A reverse proxy** on the same machine. The coordinator's port is on `127.0.0.1`, so the proxy can reach it and nothing else can.

This Caddyfile is a starting point. Zentri's tests do not cover a proxy.

```text
zentri.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

:::caution
The coordinator does not read `X-Forwarded-For`. Behind a proxy, every unauthenticated request and every failed login comes from the proxy's address, so they share one rate limit bucket: 5 a second, burst 20. Calls with a token are limited per token and are not affected.
:::

`/metrics` needs a token whenever the coordinator listens on more than loopback. In Compose it listens on `:8080` inside the container, so `/metrics` always needs one. See [Observability](/self-hosting/observability/#metrics).

## Local models with Ollama

The `ollama` profile runs Ollama next to the coordinator. ADR-0006 measured this setup on a 16 GB laptop with no GPU.

1. Start the profile:

   ```sh
   docker compose -f deploy/docker-compose.yml --profile ollama up -d
   ```

2. Pull the models once:

   ```sh
   docker compose -f deploy/docker-compose.yml exec ollama \
     ollama pull embeddinggemma:300m
   docker compose -f deploy/docker-compose.yml exec ollama \
     ollama pull qwen3:4b-instruct
   ```

3. Set these in `deploy/.env`, mount the data key as shown in [Secret files](#secret-files), and start again:

   ```sh
   ZENTRI_EMBEDDER=ollama
   ZENTRI_EMBED_BASE_URL=http://ollama:11434
   ZENTRI_EMBED_MODEL=embeddinggemma:300m
   ZENTRI_LLM_BASE_URL=http://ollama:11434/v1
   ZENTRI_LLM_MODEL=qwen3:4b-instruct
   ZENTRI_DATA_KEY_FILE=/run/secrets/zentri-data-key
   ```

4. Embed the intents stored with the old model:

   ```sh
   docker compose -f deploy/docker-compose.yml \
     run --rm --no-deps server intents reembed --all
   ```

   If you use a second Compose file, name it here too, so the command gets the same settings as the server.

The service keeps both models loaded (`OLLAMA_KEEP_ALIVE=-1`), because a cold judge load takes longer than the 5 s model timeout. It also runs each model on 4 threads. A model runner otherwise starts one thread per CPU it sees, and on a laptop with efficiency cores those slow cores hold up every step. Set `OLLAMA_THREADS` in `deploy/.env` to your number of performance cores. ADR-0006 has the measurements.

See [Calibrating dedup](/guides/calibrating-dedup/) and [Intents and dedup](/concepts/intents-and-dedup/).

## Stop and remove

`down` stops the containers and keeps the volumes:

```sh
docker compose -f deploy/docker-compose.yml down
```

:::danger
`down -v` also deletes `postgres-data`, which holds every session, intent, question and audit row. Take a [backup](/guides/backups/) first.
:::

```sh
docker compose -f deploy/docker-compose.yml down -v
```

A volume made before milestone M1 has no `zentri_coordinator` role, because Postgres creates it only when the volume is first made. Such a volume needs `down -v` once.

## Kubernetes and other installs

- `deploy/helm/zentri` is a Helm chart that runs the same steps on Kubernetes. See [Kubernetes](/self-hosting/kubernetes/).
- `deploy/install` holds the shell and PowerShell installers for the `zentri` CLI. `https://get.zentri.dev` serves them.
- Each release publishes the coordinator image to `ghcr.io/zentri-repo/zentri-server`, signed with cosign. See [Release process](/contributing/release/).

## Limitations

- The Compose file is written for one machine and for development. It has no TLS, no backups and no server health check.
- Compose does not pass `ZENTRI_MIGRATE_DATABASE_URL` to the server, and mounts no secret files. Use a second Compose file for both.
- The database URLs use `sslmode=disable`, because Postgres runs on the same Docker network.

## Related

- [Requirements and sizing](/self-hosting/)
- [Upgrades and migrations](/self-hosting/upgrades/)
- [Production setup](/getting-started/production/)
- [Server CLI reference](/reference/server-cli/)
