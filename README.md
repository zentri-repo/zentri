# zentri

**Run AI coding agents in parallel without stepping on each other's toes.**

Zentri is an open-source, self-hosted coordinator for teams that run many coding agents at once (Claude Code, Codex CLI, OpenCode, and others). It sits around unmodified agents and catches collisions at three points:

1. **Intent gateway.** `zt start "add CSV export"` compares the task against active, queued, and finished work before any agent runs. A duplicate offers to join the existing session instead of starting a new one.
2. **File claims.** Agents claim a file before they edit it. A second session that tries to edit the same file is refused, and the refusal says who holds it.
3. **Merge check.** A GitHub check fails a PR whose edits were never claimed, or that duplicates other work. `--no-verify` cannot skip it.

With the `openshell` launcher, each session runs in an [NVIDIA OpenShell](https://docs.nvidia.com/openshell/) sandbox with deny-by-default egress. Every user brings their own agent credentials. Zentri never proxies, stores, or resells model access.

![ana and ben start overlapping tickets on auth/login.go. ben runs anyway. Zentri refuses his agent's edit to the file ana holds, names her session, and fails his branch in the merge check until ana's session ends.](web/docs/public/demo/collision.gif)

The recording is `make demo`, offline. It runs the real CLI, hooks, and merge check, with a fake `claude`, a fake `tmux`, and a fake GitHub API. Offline matching cannot tell that ben's reworded ticket is the same work, so the script marks his intent `active_duplicate` in SQL, the way the LLM judge would, and says so on screen. `make demo-record` regenerates it ([ADR-0015](docs/adr/0015-release-candidate-demo-and-notarization.md)).

## Try it

```sh
curl -fsSL https://get.zentri.dev | sh    # or: brew install --cask zentri-repo/tap/zentri
zt quickstart
```

`zt quickstart` starts a coordinator in Docker on your machine, logs you in, and creates a hello world project with tasks to try. Then start an agent, and ask for the same thing twice:

```sh
cd hello-world
zt start "HELLO-1: add a button that switches the page to dark mode"
zt start "HELLO-1: add a dark mode switch"      # in a second terminal: caught
```

You need Docker with Compose v2 and `git`, and tmux 3.2 or later and Claude Code to run an agent. The agent runs as you, with no sandbox.

- **Only want to look?** `zt demo` plays two engineers against a real coordinator, then deletes itself. It needs no agent, account or API key.
- **More starters:** `zt new` lists the templates, such as a Python command line and a Node API. [Starter projects and ideas](https://docs.zentri.dev/getting-started/starter-projects/) says what each task shows.

To use Zentri in a repository you already have, follow [Add Zentri to an existing project](https://docs.zentri.dev/guides/existing-project/).

The [docs quickstart](https://docs.zentri.dev/getting-started/quickstart/) explains each step. [Step by step](#step-by-step) below runs each part by hand and adds a second engineer.

> **Status: pre-1.0. v0.2.0 is the current release.** The three catches, questions and decisions, the Slack bot, the model router, and the factory runner are built. Claude Code has run through both launchers: `local-dev`, which is **not sandboxed**, and `openshell`, which runs it in an OpenShell sandbox with an API key. Codex and OpenCode have kits that have never run in their agents. The Slack bot has run in one real workspace, for account linking and one message shortcut only. No team outside the project has used Zentri yet. [The roadmap](docs/plan/ROADMAP.md) marks each item as built, partial, or not started, and lists the known limitations.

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

## Step by step

You need Docker with Compose v2, `git`, tmux 3.2 or later, and an agent CLI. The agent defaults to `claude`. Pass `--agent "codex"`, or any command, to use another one. `zt` passes the task as the agent's last argument.

Install `zt` on macOS or Linux with `curl -fsSL https://get.zentri.dev | sh` or `brew install --cask zentri-repo/tap/zentri`, and on Windows with `irm https://get.zentri.dev/install.ps1 | iex`. Then start the coordinator. The clone is for the Compose file in `deploy/`:

```sh
git clone --depth 1 --branch v0.2.0 https://github.com/zentri-repo/zentri.git
cd zentri
echo 'ZENTRI_IMAGE=ghcr.io/zentri-repo/zentri-server:0.2.0' > deploy/.env
docker compose -f deploy/docker-compose.yml up -d --no-build
```

The first start prints a bootstrap admin token, once, in the `server` output. Pipe that output into `zt admin bootstrap`, which makes you the admin, logs you in, creates the project, and revokes the bootstrap token. It never prints a token:

```sh
docker compose -f deploy/docker-compose.yml logs server |
  zt admin bootstrap --server http://127.0.0.1:8080 --handle ana --project demo
```

If it finds no token, the coordinator is still starting. Run it again. `zt` saves your token in the OS keychain, or in a `0600` file where there is none. Plain `http://` is allowed only for a loopback host.

Run `zt doctor` next. It checks the config, token file modes, the coordinator and its version, git, tmux, the agent CLIs, docker, and openshell, and prints `ok`, `warn`, or `fail` with a hint for each. It exits 1 on a failure, prints no token, and takes `--json` for scripts.

To build from source instead, you need Go 1.27 or later and `make`. `make build-go` builds `bin/zentri`, `bin/zt`, and `bin/zentri-server`, and `make dev` builds and runs the stack in the foreground. `make build`, `make test`, and `make lint` also cover the Slack bot, which needs Node 22.19 or later and pnpm, from `corepack enable`.

From a clone of any git repository, start a task. `zt` registers it, makes a worktree on a new branch, and runs the agent in a detached tmux session:

```console
$ zt start "ENG-101: add CSV export to the reports page"
INSECURE: local-dev runs the agent directly on this machine with your user's permissions. There is no sandbox and no egress policy, ...
Started session 8d918b06 for intent f4414369 (new).
  branch    zentri/eng-101-8d918b06
  worktree  ~/.local/share/zentri/worktrees/myapp/eng-101-8d918b06
Attach with: zt attach 8d918b06
```

Ben starts the same ticket. `zt users invite ben` adds him as an engineer and prints an invite code that works once, for 15 minutes. To play ben on the same machine, give him his own config and state, and paste the code when `zt login` waits for it:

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
$ ben zt start --yes "ENG-101: add CSV export to the reports page"
You now watch @ana's work on intent f4414369. @ana was notified.
```

On a terminal `zt start` asks instead, and Enter takes the default. Without one it exits 2, so scripts pass `--resolution` or `--yes`. `--json` never asks.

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

`zt ls` lists the project's intents and `zt status` shows your local sessions and notices, both with `--json`. `zt attach` opens the agent's tmux session. `zt done` ends the session, stops the agent, deletes the session token, and keeps the branch. It refuses (exit 3) while the session's worktree or sandbox holds modified, staged, or untracked files, lists them, and changes nothing. `zt done --push` pushes the branch to `origin` (or `--remote NAME`) with your own git and never forces. `zt done --pr` also opens a GitHub pull request with your `gh` login, or `GH_TOKEN` or `GITHUB_TOKEN`, which stays on your machine. It supports `github.com` only. Support for GitHub Enterprise Server waits for a user to ask for it. If the push or the pull request fails, rerun with the same flags and the session ID. Without either flag you push and open the pull request yourself, and the merge check runs on it. A third start of ENG-101 after that is `already_done`.

Matching runs offline by default, with the heuristic extractor and the `hash` embedder. That catches the same ticket and near-identical wording, but no paraphrase. On the 349 labeled training pairs in [`examples/intents/`](examples/intents/) it matched 0 of 73 paraphrases, and a semantic embedder alone did no better.

Reworded duplicates need the optional LLM judge, which reads the closest stored tasks and answers whether they are the same work. To run it locally, start the stack with `--profile ollama` and pull two models once with `docker compose -f deploy/docker-compose.yml exec ollama ollama pull embeddinggemma:300m` and the same command for `qwen3:4b-instruct`. Then make a data key and set the variables that [`deploy/.env.example`](deploy/.env.example) lists for this setup. `embeddinggemma:300m` ships under Google's Gemma terms of use, so read them first. On a third frozen held-out set, scored once on a laptop without a GPU, this setup found 38 of its 60 active duplicates and called 4 other pairs duplicates (precision 0.905, recall 0.633). That is short of the M2.5 target of 0.95 and 0.80. A check took 5.4 s at the median and 10.8 s at p95. Compose runs Ollama on 4 threads with both models kept loaded, and 13 of 504 judge calls failed. A failed call keeps the threshold verdict. Set `OLLAMA_THREADS` to your number of performance cores. Any OpenAI-compatible endpoint also works for both models (`ZENTRI_EMBEDDER=openai`, `ZENTRI_LLM_BASE_URL`), but none was measured. [ADR-0006](docs/adr/0006-intent-pipeline.md#calibrated-defaults) has the calibration.

When the agent is `claude`, `codex`, or `opencode`, `zt start` writes its kit into `<worktree>/.zentri/`, which git ignores, and starts the agent with it. The kit runs `zentri mcp`, an MCP server with the coordinator's tools, and a hook before every edit. The hook claims the file first. If ben's agent then tries to edit a file ana's session holds, Claude Code refuses the edit and tells the agent:

```text
Zentri: another session holds a file this edit would change.
- src/report.go is held by @ana (session 6fce6c79, working on "eng 301 add csv export reports page")
Work on something else, or ask the holder to release it, then retry. Do not write the file another way.
```

ana's agent hears about it at the end of its next tool result. When the coordinator is unreachable, edits are refused after 8 s, unless a lead sets the project's `edits_fail_open`. A shell command that changes a held file is caught afterwards, and the agent is told to revert it. A commit runs the repo's own pre-commit hook, warns about held files, sends the coordinator a snapshot of the session's diff, and commits anyway.

Before its first edit the agent submits a plan with `zentri_submit_plan`: a summary, its steps, and the files and public symbols it expects to touch. The coordinator tells both sessions when a plan overlaps another session's claims, plan, or symbols, and when two sessions add the same public symbol, or one whose name is close (`overlap_symbol`, `symbol_near_duplicate`). `zentri_get_session_diff` shows the other session's changes. When the work a queued intent waits for ends, its owner is told, and `zt start --queued <intent>` starts it. `zt upload FILE` copies a file into the worktree for the agent to read, and [`integrations/terminal/`](integrations/terminal/) binds a key that pastes a clipboard image that way.

[`adapters/`](adapters/) documents each kit, and [ADR-0007](docs/adr/0007-mcp-and-agent-adapters.md) the design. Any other agent gets only the git hooks.

The hooks only warn at commit time, and `--no-verify` skips them. The gate is the merge check on the pull request. The coordinator compares the pull request's changed files with its own claims and fails a session branch that changed a file it never claimed, a file another session holds, or work that duplicates an active intent. A branch a person pushed is checked for held files only. It runs as a GitHub Action with the job's `GITHUB_TOKEN`, or as a GitHub App. Branch protection must require it. [`integrations/github-check/`](integrations/github-check/README.md) has the setup, and [`docs/architecture/merge-check.md`](docs/architecture/merge-check.md) the flow.

An agent that hits a gap asks a person with `zentri_ask` instead of guessing. A product question goes to whoever started the task, and a technical one to the session's owner. Each reads it phrased for their level: `plain` or `technical`, set when an admin creates the user or later with `zt users set-skill`, else taken from the role. The call returns at once with a pending handle, and the answer reaches the agent as a notice. Unanswered questions are reminded, escalated to the org's leads, and expire, after 15 minutes, 1 hour, and 24 hours for a blocking question. A question close to one a person already answered in the project gets that answer at once, and says so. With the offline `hash` embedder that catches near-identical wording only.

```sh
zt questions                                # open questions you may answer
zt questions answer 0192f3a1 --option 2     # or --text "..."
zt decisions --status proposed              # decisions waiting for review
zt decisions approve 0192f3b7 --comment "ok with the backfill plan"
zt stats --days 30                          # duplicates prevented, conflicts avoided, answers reused, time to answer
zt users set-skill ana plain                # your own level, or anyone's as an admin; default clears it
```

The agent records what it decides with `zentri_propose_decision` and finds earlier decisions with `zentri_search_decisions`. The coordinator never lowers the risk the agent states, and raises a low one that names a risky area such as a schema migration, authentication, or payments. A low-risk decision is accepted at once. A high-risk one fails its session's branch in the merge check until a lead or admin other than its proposer approves it, and a session token can never approve. The agent keeps the task's PRD with `zentri_update_prd`, and the `zentri-prd` and `zentri-adr` skills in each kit give the templates. Each command takes `--json`, and prompts only on a terminal. [ADR-0009](docs/adr/0009-questions-decisions-approvals.md) has the design, and [the schema doc](docs/architecture/schema.md#value-metrics) defines each `zt stats` number.

A project that pays per token for its agents can route each task to a cheap or a frontier model. The router is off until a lead turns it on, and it routes only a session you start with `--credential api-key` (or `ZENTRI_CREDENTIAL=api-key`), never a subscription. Rules on the prompt pick the tier. A frontier term such as `security` or `migration`, or a long prompt, gets the frontier model, and a cheap term such as `typo` or `docs`, or a short prompt, gets the cheap one. Anything else gets frontier, unless the project lets the coordinator's LLM break the tie. `zt start` passes the model as the agent's own setting, `--model` for Claude Code and Codex and the config's `model` for OpenCode, and prints which model and why. Zentri never sees the agent's model traffic or its credentials, and `zt stats` counts the routes. [ADR-0011](docs/adr/0011-model-router.md) has the design.

```sh
zt router set --file router.json    # leads only; zt router set --help shows the file
zt router show
zt start --credential api-key "Fix the typo in the install docs"
```

To run the agent in an OpenShell sandbox instead, run an OpenShell v0.1.10 gateway and point the `openshell` CLI at it. On native Linux, keep the gateway's default host networking for its supervisor, so the sandbox reaches a coordinator on loopback. Then build the image for your agent once and start with `--launcher openshell`, or set `ZENTRI_LAUNCHER=openshell`.

```sh
make sandbox-image AGENT=claude-code     # or codex, opencode
zt start --launcher openshell "ENG-101: add CSV export to the reports page"
```

The sandbox clones the session branch from a bundle and runs the agent as uid 1000 with deny-by-default egress. Only `zentri` reaches the coordinator, only the agent and the commands it starts reach its vendor's hosts, and only `git` reaches origin. The kit is managed config under read-only `/etc`, so the agent cannot remove its hooks or turn on fail-open, and the session token is a `0600` file, never an environment variable. Your agent's credential comes from an OpenShell provider you create on the gateway and name in `ZENTRI_OPENSHELL_PROVIDERS`. No other provider is attached. `zt attach` opens the agent's tmux session in the sandbox and `zt upload` copies into it. `zt done` refuses while the sandbox holds uncommitted work, then brings the branch home and deletes the sandbox. When the agent has exited, nothing can commit there, so `zt done` says how to copy a file out, and `zt done --discard` drops that work after you confirm it, then brings the branch's commits home. An image built before M5 leaves no list of uncommitted work when its agent exits, and `zt done` then exits 1, so rebuild it. `make e2e-openshell` runs this flow with a stub agent in a real sandbox, and it passed on macOS with Docker Desktop and on GitHub's `ubuntu-latest`. Claude Code has run in a sandbox on macOS through the factory runner, with an API key. A subscription sign-in inside a sandbox, Codex, and OpenCode have not. [`sandbox/openshell/`](sandbox/openshell/images/README.md) has the policies and images, and [`docs/architecture/sandbox.md`](docs/architecture/sandbox.md) the flow.

Claims also work over HTTP. A session claims a file with its token, and a second session asking for the same file is told who holds it:

```sh
S=$(zt status --json | jq -r '.sessions[0].local.session_id')
F=$(zt status --json | jq -r '.sessions[0].local.token_file')
curl -s -H @<(printf 'Authorization: Bearer %s\n' "$(cat "$F")") -d '{"paths":["cmd/main.go"]}' http://127.0.0.1:8080/v1/sessions/$S/claims | jq

# Check the audit log's hash chain
docker compose -f deploy/docker-compose.yml run --rm --no-deps server audit verify
```

The API is described in [`server/internal/api/openapi.yaml`](server/internal/api/openapi.yaml), the schema in [`docs/architecture/schema.md`](docs/architecture/schema.md). Prometheus metrics are at `/metrics`. Beyond loopback they need an admin token or an integration token with scope `metrics:read`. Set `OTEL_EXPORTER_OTLP_ENDPOINT` to export traces.

A data volume created before M1 lacks the coordinator's database role. Reset it once with `docker compose -f deploy/docker-compose.yml down -v`.

Tests:

```sh
make test                  # unit tests
make test-integration      # against ZENTRI_TEST_DATABASE_URL, or a throwaway Postgres container
make lint e2e              # e2e needs make build and a local Docker engine
make demo                  # the M4 collision scenario alone
make e2e-openshell         # a stub agent in a real OpenShell sandbox; not part of make e2e
```

`make e2e` runs one script per milestone. `scripts/e2e-m3.sh` starts two sessions and plays both agents through the real `zentri mcp` shim, kit hooks, and `/mcp`: a refused edit, a shell write caught afterwards, overlapping plans, the same and similar symbols committed in each session, a diff read, an upload, a queued intent that unblocks and starts, and an outage. When `claude` is installed it also runs `claude plugin validate --strict` on the kit. `scripts/e2e-m4.sh`, which `make demo` runs alone, plays two engineers who start overlapping work. One agent is refused a file and writes it through the shell anyway, and the merge check, run through the Action's script against a fake GitHub API, fails that branch until the other session ends. It uses the `local-dev` launcher and a stub agent, and needs Docker, `git`, `curl`, `jq`, `openssl`, and `python3`. `scripts/e2e-m5.sh` has an agent ask over MCP and a person answer with `zt questions`, then a second agent's similar question answered from reuse. A high-risk decision fails its branch until another lead approves it, and its proposer, an engineer, and the session token are refused. `zt done` refuses a worktree with uncommitted files. It also verifies the audit chain and checks that the coordinator's role cannot delete M5 rows or rewrite what a person or an agent wrote. `scripts/e2e-m5b.sh` runs the Slack bot from `make build` in HTTP mode between a fake Slack and the coordinator, so it also needs Node 22.19 or later. People link their accounts, a requester is told her request duplicates work in progress, an engineer answers his agent from the Slack form, and only a lead can approve a high-risk decision. Forged, stale, and replayed requests get 401, and the outbox retries a post that Slack failed. A watcher notice reaches its engineer in Slack, and the first sweep deletes a delivery queued 31 days ago. With the router on, a typo fix gets the cheap model, a redesign the frontier one, and a subscription session none.

`ZENTRI_TEST_DATABASE_URL` must name a role that can create databases and roles. Each test creates its own database and drops it afterwards.

## Slack bot

`integrations/slack-bot` lets people who never open a terminal link their account, ask for work, answer agents' questions, and review decisions from Slack. The coordinator still decides every request. Work asked for in Slack waits in the queue until a lead, or its owner when an engineer, starts it with `zt start --queued <intent>`. [Its README](integrations/slack-bot/README.md) covers setup, [ADR-0010](docs/adr/0010-slack-bot.md) the design, and [NEEDS.md](docs/plan/NEEDS.md#slack) what the owner must provide. Its tests use a fake Slack and a fake coordinator, and `scripts/e2e-m5b.sh` runs it between a fake Slack and the real coordinator. One real workspace has run it, in Socket Mode, for account linking and the "Add to Zentri context" shortcut.

## Website and docs

`web/site` is the marketing site for zentri.dev, and `web/docs` is the documentation for docs.zentri.dev. Both are static Astro sites, deployed by hand with `deploy-web.yml` ([ADR-0012](docs/adr/0012-website-and-docs.md)). They need Node 22.23.4 or later and pnpm through corepack, and their browser tests use the installed Google Chrome.

```sh
make build-web test-web lint-web   # also part of make build, make test, and make lint
make lighthouse                    # Lighthouse CI, 95 or more in every category
make docs-gen                      # rewrite the generated reference pages
```

The docs' pages for the `zt` and `zentri-server` commands, the MCP tools, configuration, environment variables, and metrics are generated from the code. `go test` fails when one is stale, and `make docs-gen` rewrites them. The HTTP API pages are built from `server/internal/api/openapi.yaml`.

## Repository layout

| Path | What lives there |
| --- | --- |
| `server/` | Coordinator: HTTP API, MCP server, workers, migrations |
| `cli/` | The `zentri` CLI (installed as `zt` too) |
| `pkg/` | Go code shared by the CLI and the server |
| `adapters/` | Per-agent kits: Claude Code, Codex, OpenCode, generic MCP |
| `sandbox/openshell/` | OpenShell policy templates and sandbox images per agent |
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
