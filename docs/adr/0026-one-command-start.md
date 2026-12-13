# 0026. One-command start: the CLI embeds the Compose stack and the starter projects

- Status: Accepted (built on 2026-12-12)
- Date: 2026-12-12
- Deciders: owner (asked on 2026-12-12 for a start that is "ridiculously easy", with demos and templates out of the box)

## Context

The quickstart had eight steps. A new user cloned this repository for its Compose file, wrote an `.env`, piped a log into `zt admin bootstrap`, and then needed a git repository of their own before anything happened. There was no hello world project. `make demo` needs a clone and a build.

The installer gives a user one binary. Everything else has to come from it, or from a download.

## Decision

1. **`zt quickstart`** starts Postgres and the coordinator with Docker Compose, makes the user its admin through the existing bootstrap, and creates the `hello-world` project. Every step first checks whether it is done, so a second run repairs or restarts and keeps the data. It refuses to replace a login to another coordinator.
2. **The binary embeds `deploy/docker-compose.yml` and `deploy/postgres/init`.** One Compose file serves self-hosting, the end-to-end tests and the quickstart. `zt` writes it to `$XDG_STATE_HOME/zentri/quickstart` with an `.env` (mode 0600) that holds random database passwords, free loopback ports, and the image that matches the CLI's release.
3. **`zt demo`** runs the same stack under another name for a few seconds, plays two people against it, and deletes it. The coordinator, its duplicate check and the edit hook are real. `zt` sends what the agents would send, and the output says so.
4. **`zt new TEMPLATE`** copies a starter project that the binary embeds from `examples/templates/`, makes the first commit, and adds the project to the coordinator. Templates have no package to install. Each carries tasks that show one behavior of Zentri.
5. **No new trust.** `zt` runs the `docker` on the user's PATH. `ZENTRI_`, `POSTGRES_` and `COMPOSE_` variables from the user's shell do not reach it. Every port binds to 127.0.0.1. The bootstrap token is read from the log, used once and revoked, and is never printed.

## Consequences

- Installing `zt` and running one command is enough to reach a first task. Docker, tmux and the agent stay the user's to install, and `zt quickstart` names what is missing.
- A change to the Compose file reaches quickstart users only with a new CLI release.
- The quickstart uses `local-dev`, so its agents are not sandboxed. The command and the page say so.
- `zt quickstart` from a development build uses the local image `zentri-server:dev`, because no published image matches it.

## Alternatives considered

- **Download the Compose file at run time.** It adds a network fetch that needs its own signature check. The binary is already signed.
- **A coordinator inside the CLI with an embedded database.** It would avoid Docker, but Zentri needs Postgres with pgvector, and it would be a second way to run the server that nobody operates.
- **A GitHub template repository or a Codespaces button.** Both start in a browser. They need a new public repository, and Codespaces bills the user. They can be added later on top of the same templates.
