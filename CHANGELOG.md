# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Sandboxing and enforcement (M4), designed and recorded in ADR-0008:
  - The merge check. `POST /v1/projects/{project_id}/merge-check` takes a PR's branch, head SHA, and at most 3000 changed paths, and computes the verdict from the coordinator's own claims, sessions, and intents in one read-only snapshot. It fails on `unclaimed` (a file the PR's session never claimed), `held` (a file another live session holds), `duplicate` (the session ran anyway over an intent that is still active), and `session` (a `zentri/` branch that names no session, or two). A branch that is not a session branch is checked for `held` only. Any user of the org and any integration token with `checks:read` may call it, and session tokens get 403. It writes nothing.
  - `integrations/github-check/action.yml`, a composite Action that runs the merge check with `GITHUB_TOKEN` and an integration token, on `pull_request_target`, without checking out the PR. It pages through the PR's files, fails closed on a fork branch named `zentri/...`, on more than 3000 files, or on a short listing, writes the summary to the job summary, and exits 1 on a failure.
  - The GitHub App adapter in `integrations/github-check/app` and the command `zentri-github-check`. It verifies `X-Hub-Signature-256` before it parses a delivery, creates `zentri/merge-check` check runs, and fails closed. It is tested only against fakes, since no App exists, and it is not built by `make build` or released yet.
  - `zt doctor [--json]` checks the config, token file modes, the coordinator, the user token, the coordinator's version and embedder, git, tmux, the agent CLIs against the versions their kits target, docker, and openshell. It exits 1 on a failure and prints no token.
  - `GET /v1/server` reports the coordinator's version and embedder to a user or admin token.
  - `scripts/e2e-m4.sh`, run by `make e2e` and `make demo`: the collision scenario of two engineers on one file, with the hooks, the merge check, and the Action's script against a fake GitHub API, on the `local-dev` launcher with a stub agent.
  - The `openshell` launcher, chosen with `zt start --launcher openshell`, `ZENTRI_LAUNCHER`, or `launcher` in the config file. It drives the OpenShell v0.1.10 CLI (`ZENTRI_OPENSHELL` names another binary) against a gateway you run, and refuses older releases. It uploads a git bundle of the session branch, the prompt, and the session token as a `0600` file at `/var/lib/zentri/session.token`, never through `--env`. It passes `--no-auto-providers` and only the providers in `ZENTRI_OPENSHELL_PROVIDERS`. `zt attach` opens the agent's tmux session in the sandbox. `zt done` bundles the branch in the sandbox, fetches it home with `fsckObjects`, fast-forwards the host branch, and deletes the sandbox. `local-dev` stays the default.
  - Per-kit OpenShell policies in `sandbox/openshell/policies/`, deny-by-default, for `claude-code`, `codex`, `opencode`, and `stub`. They allow the coordinator for `zentri` only, the vendor's core hosts for the agent binary only, and origin's host for `git` only. `scripts/check-openshell-policies.sh` runs in `make lint` and adds `openshell policy lint` when the CLI is present (`OPENSHELL_BIN`).
  - `zentri sandbox run`, the sandbox's main process. It waits for the launcher's uploads, clones the bundle, runs the heartbeat in-process, and runs the agent in tmux. `zentri sandbox image KIT` prints the image name for this build.
  - `zentri kit render --target sandbox` writes a kit as managed config under `/etc` (`/etc/claude-code`, `/etc/codex`, `/etc/opencode`) and the marker `/etc/zentri/sandbox`. With the marker present, the hooks read `edits_fail_open` only from `ZENTRI_EDITS_FAIL_OPEN`.
  - `sandbox/openshell/images/` and `make sandbox-image AGENT=claude-code|codex|opencode|stub`. Images are built locally on the pinned `nvcr.io/nvidia/base/ubuntu:24.04` with git, tmux, and a Linux `zentri`. Each vendor binary is checked against a pinned sha256. Nothing is published.
  - `zt upload` into an `openshell` session goes through `openshell sandbox upload` to `<clone>/.zentri/uploads/<name>`, with the same checks and limits.
  - `make e2e-openshell` (`scripts/e2e-openshell.sh`) runs a stub agent in a real OpenShell sandbox with a private gateway and coordinator, and checks the token file, read-only `/etc`, denied egress, the heartbeat, the hook, an upload, and `zt done`. It passed on macOS with Docker Desktop. It is not part of `make e2e`. The workflow `.github/workflows/openshell.yml` runs it on `ubuntu-latest`, where it passed. On a native Linux engine the gateway's supervisor runs on the host network, and on Docker Desktop on the bridge. The gateway and the coordinator listen on 127.0.0.1 only.
- Plans, overlap, and the symbol index (M3 slice 2), recorded in ADR-0007 under "Slice 2 as built":
  - `zentri_submit_plan` and `zentri_get_session_diff`, so `/mcp` serves all nine tools. REST gains `POST /v1/sessions/{session_id}/plans`, `POST /v1/sessions/{session_id}/snapshots`, and `GET /v1/sessions/{session_id}/diff`. Only a session's own token posts its plans and snapshots, each 30 a minute. A diff comes back as numstat, symbols, and patch slices of at most 24 KiB, and only to the same project.
  - Migration `00005_plans_snapshots.sql`: insert-only `plans`, `session_snapshots`, and `session_symbols`, `pg_trgm` with a trigram index on symbol names, and the notice kinds `overlap_symbol`, `overlap_plan`, `symbol_near_duplicate`, and `intent_unblocked`. `zentri_app` gets only `SELECT` and `INSERT` on the new tables.
  - The pre-commit hook sends a cumulative snapshot: numstat, the public symbols the session added or changed, and the patch against the base commit, in at most 1 MiB with the patch at most 512 KiB. It still fails open after 5 s.
  - A public symbol index in the CLI. TS, TSX, JS, and Python use gotreesitter v0.58.0 with four grammars, Go uses `go/parser`, and SQL uses regexes. Tests, migrations, and Next.js route handlers are read by their paths. Other files give no symbols. A file past 1 MiB, one the parser rejects, or one whose parse runs past 1.25 s falls back to regexes. `pkg/symbols` holds the record both sides share, and the coordinator checks every symbol as untrusted input and computes its normalized name itself.
  - `scripts/check-cgo.sh`, run by `make build`, fails when a binary needs cgo, when the build tags drift between the Makefile, `.golangci.yml`, and `.goreleaser.yaml`, or when `zentri-server` links the parser.
  - Overlap notices. The same symbol in two active sessions raises `overlap_symbol` for both, and a `pg_trgm` similarity of at least 0.63 within one kind raises `symbol_near_duplicate`. A plan's result lists the sessions whose claims, plan files, symbols, or plan summary overlap it, and each of them gets `overlap_plan`.
  - `zentri-server overlap calibrate` and `scripts/calibrate-symbols.sh`, with 240 labeled name pairs in `examples/symbols/` and 200 frozen held-out pairs in `examples/symbols/heldout/`. At 0.63 the held-out set scored precision 0.710 [0.611, 0.792] and recall 0.660 [0.563, 0.745].
  - The secret scanner also redacts plan summaries and steps, and snapshot patches, signatures, and docs, and audits `plan.redacted` and `snapshot.redacted`.
  - Queued intents. When an intent ends, each owner of a queued intent waiting on it gets `intent_unblocked`. `zt ls` lists the queued work you can start, and `zt start --queued <intent>` starts it through `POST /v1/intents/{intent_id}/start`. Nothing starts by itself.
  - `zt upload <file> [--session ID]` copies a file of at most 50 MiB into `<worktree>/.zentri/uploads/` and prints the path to paste. It refuses symlinks and writes only inside the worktree.
  - `integrations/terminal/`: `zt-paste` for macOS and Linux, `zt-paste.ps1`, `tmux.conf`, and `wezterm.lua`. One key saves the clipboard image, uploads it, and types the path into the pane. It is opt-in.
  - `zentri_context` returns the session's plan, and a note also reaches sessions whose plan files or snapshot paths cover its paths. The Claude Code skill asks for a plan before the first edit.
  - `scripts/e2e-m3.sh` adds overlapping plans and symbols, a diff read, an upload, and a queued intent that unblocks and starts.
- MCP and agent adapters (M3 slice 1), designed in ADR-0007:
  - `POST /mcp` on go-sdk v1.8.0, stateless with JSON responses. It takes only a session token as a bearer and refuses cross-site browser requests. Seven tools, `zentri_claim_file`, `zentri_release_file`, `zentri_heartbeat`, `zentri_check_inbox`, `zentri_list_active_sessions`, `zentri_post_note`, and `zentri_context`, each through the same `authorize()` actions and services as REST.
  - A notice digest on every MCP result and every claim, heartbeat, and note response. Repeats fold into one notice with a count. A priority registry picks at most 3 lines of at most 160 characters, and `zentri_check_inbox` acks them.
  - Migration `00004_mcp_notices.sql`: notice `dedup_key`, `count`, and `delivered_at`, the kinds `unclaimed_edit` and `note`, session `activity`, and the per-project `edits_fail_open` switch (`PATCH /v1/projects/{id}`, lead or admin).
  - `POST /v1/sessions/{id}/notes`, 10 a minute and 1 KiB each. A secret scanner redacts credentials before a note is stored and audits the kinds it found.
  - Claim requests take `already_edited`. A renewal of paths the session already holds no longer counts toward the claim rate, and the sweeper counts silence from the later of the last heartbeat and the coordinator's start (ADR-0005, as amended).
  - `zentri mcp`, a stdio MCP server that forwards to `/mcp` with the session token read from `ZENTRI_SESSION_TOKEN_FILE`.
  - `zentri hook <agent> <event>` for Claude Code, Codex, and OpenCode. `pre-edit` claims each file before the agent edits it, denies a file another session holds and names the holder, retries for up to 8 s, fails closed when the coordinator is unreachable unless the project fails open, and always answers within 10 s. `post-shell` claims what a shell command changed and tells the agent to revert a held file. `session-start` and `prompt` hand the agent its digest.
  - Kits in `adapters/claude-code`, `adapters/codex`, `adapters/opencode`, and `adapters/generic-mcp`, embedded in the CLI. `zt start` writes them into `<worktree>/.zentri/`, which ignores itself, and wires them into each agent's argv and environment. Claude Code before 2.1.295 is refused.
  - Session git hooks through `GIT_CONFIG_COUNT` and `core.hooksPath`. Each runs the repo's own hook first. `pre-commit` then claims the staged paths, warns about held ones, never blocks, and gives up after 5 s.
  - `scripts/e2e-m3.sh`, run by `make e2e`: two sessions, one file, through the real shim, the hooks from the written kit, and `/mcp`.
- Dedup quality (M2.5), recorded in ADR-0006:
  - An optional LLM judge. When `ZENTRI_LLM_BASE_URL` is set, the judge reads the incoming prompt next to each of the 3 closest candidates whose cosine is in [`judge_cosine`, `duplicate_cosine`) and answers `same`, `overlap`, or `different` through a strict one-key JSON schema. A `same` is asked again with the texts swapped, and the second answer stands, which removed 4 of a small model's 10 false duplicates on the training set. A shared `ticket_ref` and a near copy decide without it. The judge reads raw prompts, so it runs only when `ZENTRI_DATA_KEY_FILE` is set, and only on tasks stored with that key. The coordinator warns at start-up when the judge step is set without the key. Both texts are marked untrusted, look-alike tags are neutralized, and a text over 4 KiB is not judged. A failed call keeps the threshold verdict and stops the judge for that check. With no LLM configured nothing changes.
  - Ticket roles. A ticket decides a match only when it is the task's subject. An ID named in passing, with a cue such as "see", "blocked by", or "same release as" before it or "already" or "is rewriting" after it, is mentioned and never decides. The `ticket_ref` is the first ticket that is not mentioned. Mentioned tickets are not stored, and intents registered earlier keep their ticket.
  - The LLM extractor's schema gains `mentioned_tickets`. The model may only demote the heuristic's ticket, never promote one, so a prompt cannot argue a passing ticket into a duplicate. `TestPassingTicketDoesNotMakeADuplicate` covers that.
  - A check model budget. Extraction, embedding, and every judge call of one check share 25 s, so a check stays inside the 30 s write timeout at any `ZENTRI_MODEL_TIMEOUT`. Database queries keep the request's deadline.
  - A duplicate found only by the judge offers `run_anyway` and has no default choice, so `zt start --yes` never joins on a misread.
  - Migration `00003_judge_cosine.sql`: a per-project `judge_cosine` threshold.
  - `ZENTRI_LLM_STEPS` (`judge`, `extract`, or both) and `ZENTRI_LLM_REASONING_EFFORT`.
  - Ollama embedders take any model with a 768-dimension output or Matryoshka truncation. `deploy/.env.example` documents `embeddinggemma:300m` with the `qwen3:4b-instruct` judge.
  - `zentri-server intents calibrate` gains `--heldout`, which can be repeated to score several sets, `--judge`, `--judge-floor`, `--judge-ceiling`, `--judge-top`, `--judge-existing`, `--text`, `--embed-prefix`, and `--cache`. It reports latency p50 and p95, judge calls, how often a duplicate's own task ranks among the 1, 3, and 5 closest, and a 95% Wilson interval on each class's precision and recall.
  - A training set of 349 labeled pairs and two frozen held-out sets in `examples/intents/`: 164 pairs in `heldout/` and 174 pairs in `heldout-v2/`, written by a fresh writer before the ticket-role code.
  - Measured on both held-out sets, on a laptop without a GPU: `embeddinggemma:300m` with the `qwen3:4b-instruct` judge at the default 5 s timeout reached `active_duplicate` precision 0.879 and recall 0.558 on the fresh set, and 0.929 and 0.260 on the first one, against 0.857 and 0.231, and 0.500 and 0.020, without the judge. At a 25 s timeout it reached 0.911 and 0.788 on the fresh set. Both miss the M2.5 target of 0.95 and 0.80. A check took 5.7 s at the median and 11.8 s at p95 on the fresh set. A sweep of judge timeouts from 5 s to 25 s kept the 5 s default, the only one that held both precision floors on the training set. ADR-0006 has the tables.
- Intent dedup (M2), designed in ADR-0006:
  - Migration `00002_intents.sql`: `intents` with a 768-dimension pgvector column and HNSW index, the embedding model name, forks, ticket, touched areas, and an encrypted raw prompt. Per-project `intent_thresholds`, and notices addressed to a user.
  - A heuristic extractor that always runs, plus an optional LLM extractor on any OpenAI-compatible endpoint with a strict JSON schema. The LLM may add only a summary and touched areas, and its output is checked against the prompt.
  - Embedders: `hash` (offline, the default), `ollama` (`nomic-embed-text`), and `openai` (any OpenAI-compatible `/v1`). The coordinator checks the vector size at start-up and warns that `hash` catches near-identical wording only.
  - Matching against active, queued, and finished work, with ranked candidates and reasons. Vectors are compared only within one embedding model. When a model is down, registration still matches on tickets and areas, records the degraded step, and a background job re-embeds later. `zentri-server intents reembed` does it by hand.
  - Classes `new`, `active_duplicate`, `already_done`, and `partial_overlap`. Resolutions `merge`, `queue`, `run_anyway`, `fork`, `join_as_watcher`, and `escalate`. Watcher and escalation notices reach users through `GET /v1/me/notices`.
  - Atomic registration under a per-project advisory lock and a 5 s dedup window. Twenty parallel identical starts register exactly one intent.
  - Raw prompts sealed with AES-256-GCM, bound to their project and intent, when `ZENTRI_DATA_KEY_FILE` is set.
  - API: `POST /v1/projects/{project_id}/intents/check`, `POST` and `GET /v1/projects/{project_id}/intents`, `GET /v1/intents/{intent_id}`, `POST /v1/intents/{intent_id}/status`, and `GET` and `PUT /v1/projects/{project_id}/intent-thresholds`.
  - A labeled dataset of 97 pairs in `examples/intents/` and `scripts/calibrate-intents.sh`, which reports precision and recall per class. The calibrated defaults are in ADR-0006.
  - `pkg/launcher` with the `local-dev` launcher: a git worktree and a detached tmux session, marked insecure because the agent is not sandboxed.
  - Metrics `zentri_intents_registered_total` and `zentri_intent_degraded_total`.
- The `zt` CLI (M2): `zt login`, `zt start`, `zt ls`, `zt attach`, `zt status`, and `zt done`.
  - `zt login` redeems an invite, read from stdin with `--invite -` or from `ZENTRI_INVITE`, and saves the user token in a `0600` config file. It refuses plain http to a host that is not loopback and never follows a redirect. No command prints a token.
  - `zt start` shows a match with its candidates and choices. On a terminal it asks. Elsewhere it exits 2 so a script can rerun it with `--resolution` or `--yes`. New work launches the agent through `local-dev` with the session token in a `0600` file and a heartbeat beside it. `--fork` starts a competing attempt.
  - `zt ls` and `zt status` take `--json`. `zt done` ends the session, stops the agent, deletes the token file, and keeps the branch for you to push. Automated push and pull request land in M4.
- End-to-end test `scripts/e2e-m2.sh`, run by `make e2e`: two engineers start one ticket, the second joins as watcher, a same-user duplicate offers four choices, and everything runs offline.
- Coordinator core (M1), designed in ADR-0005:
  - Embedded goose migrations for orgs, projects, users, user profiles, invites, tokens, sessions, file claims, notices, and the audit log. Schema and ERD in `docs/architecture/schema.md`.
  - `zentri-server serve`, `migrate up`, `audit verify`, and `version`. `-version` still works.
  - Token auth per ADR-0003: user, session, admin, and integration tokens stored as SHA-256 hashes, a bootstrap admin token printed once, one-time invites, token refresh and revoke, and a single `authorize()` table for every route. Tokens are redacted in logs.
  - Per-token and per-IP rate limits, and a 1 MiB request body limit.
  - Sessions with a state machine, heartbeats, and a sweeper that abandons silent sessions. Terminal states release claims and revoke the session token.
  - File claims with partial grant, a 30-minute TTL renewed by heartbeat, holder details on denial, `claim_conflict` notices to both sessions, and a per-session quota and rate limit.
  - `pkg/paths`, the path normalization shared by the CLI and the server.
  - A hash-chained, append-only audit log written in the same transaction as each change.
  - OpenAPI 3.1 spec at `server/internal/api/openapi.yaml`, with a test that keeps it in step with the router.
  - Prometheus metrics at `/metrics`, and OpenTelemetry traces when `OTEL_EXPORTER_OTLP_ENDPOINT` is set.
- Integration tests against real Postgres. `make test-integration` starts a throwaway container when `ZENTRI_TEST_DATABASE_URL` is unset.
- End-to-end test `scripts/e2e-m1.sh`, run by `make e2e`.
- ADR-0005: coordinator persistence, file claims, and the audit chain, with pinned dependency versions.

### Changed

- `/metrics` needs a bearer token when the coordinator listens beyond loopback, which includes Compose, where it listens on `:8080` in its container. An admin token passes, and so does an integration token with the new scope `metrics:read` (`POST /v1/integration-tokens`). On `127.0.0.1`, `::1`, or `localhost` it stays public (ADR-0008).
- `zt done` no longer says that M4 automates the push and the pull request. Zentri does not push or open one.
- `make test-integration` and `scripts/calibrate-symbols.sh` remove their Postgres container's anonymous data volume. Each run used to leave one behind.
- A session's `edits_fail_open` moved from `.zentri/session.json`, which the agent can write, into the launcher's `0600` state file next to the session token. While the coordinator is unreachable, the edit hook denies the edit when that file is missing, open to the group or others, or names another session.
- A ticket named in passing no longer makes two tasks the same work. Only a ticket that is each task's subject decides, as M2's rule let "see LED-88" match a task for LED-88. Intents registered before this change keep the ticket they were stored with.
- With an LLM configured, only the judge runs by default. The LLM extractor no longer runs unless `ZENTRI_LLM_STEPS` includes `extract`, so set `ZENTRI_LLM_STEPS=extract,judge` to keep the M2 behavior. On the 63 training pairs that name a ticket, it took `same_ticket` from 27 of 27 right to 17, because a ticket the model leaves out is demoted, and 48 of its 126 calls timed out at 25 s. It also adds a model call before the judge.
- Go 1.26 or later is required.
- Compose passes the intent model settings to the coordinator (`ZENTRI_EMBEDDER` and friends, see `deploy/.env.example`). The defaults run offline.
- Compose runs a one-shot `migrate` service as the database owner, then serves as `zentri_coordinator`, a role without `DELETE` or `UPDATE` on the audit log. Set `ZENTRI_APP_DB_PASSWORD` in `deploy/.env`. A data volume created before this change needs `docker compose -f deploy/docker-compose.yml down -v` once.
- The coordinator image runs `serve` by default.

- `zentri` CLI, also installed as `zt`, with `--version` and `version`.
- `zentri-server` coordinator with `-version`, `/healthz`, and `/readyz`. `/readyz` reports ready only when Postgres answers.
- `deploy/docker-compose.yml` with Postgres 16 and pgvector, the coordinator, and an optional Ollama profile.
- Distroless, non-root container image for the coordinator (`server/Dockerfile`).
- `Makefile` targets for build, test, integration tests, lint, local dev, end-to-end test, and release dry run.
- End-to-end test `scripts/e2e-m0.sh`.
- CI workflows: lint, unit and integration tests, build, shellcheck, license headers, DCO, CodeQL, end-to-end, and a release dry run. Publishing stays off until the owner approves it.
- GoReleaser configuration for Linux, macOS, and Windows archives, checksums, SBOMs, and container images.
- Apache-2.0 `LICENSE` and `NOTICE`, and a draft `ee/LICENSE` that is not in force.
- `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md` (Contributor Covenant 2.1), `SECURITY.md`, and `GOVERNANCE.md`.
- ADR-0001 to ADR-0004: languages and monorepo layout, open-core boundary, auth model and tokens, and sandbox strategy.

[Unreleased]: https://github.com/zentri-repo/zentri/commits/main
