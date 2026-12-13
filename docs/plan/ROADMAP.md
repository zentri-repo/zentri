# Roadmap

Status legend: `[x]` done and verified, `[~]` stubbed or partial (reason given), `[ ]` not started.

Each milestone ends with green CI, updated docs, updated `ROADMAP.md` and `NEEDS.md`, a demo note, and a commit.

## M0: Foundations (done)

Goal: a repository that builds, tests, lints, and runs `docker compose up`, with the core decisions written down.

- [x] Repository skeleton from the brief, plus `pkg/` for code shared by the CLI and server ([ADR-0001](../adr/0001-languages-and-monorepo.md))
- [x] `LICENSE` (Apache-2.0), `NOTICE`, `ee/LICENSE` placeholder (not in force)
- [x] Community files: `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, `GOVERNANCE.md`, `CHANGELOG.md`
- [x] `Makefile` targets: `build`, `test`, `test-integration`, `lint`, `dev`, `e2e`, `release-dry-run`, `demo`, `clean`
- [x] CI skeleton: `ci.yml`, `e2e.yml`, `release.yml` (dry run), `codeql.yml`, `dependabot.yml`, DCO check, license-header check, shellcheck
- [x] ADR-0001 languages and monorepo, ADR-0002 open-core boundary, ADR-0003 auth and tokens, ADR-0004 sandbox strategy (OpenShell v0.1.10)
- [x] `THREAT_MODEL.md` draft (STRIDE, each threat mapped to a mitigation, a test, and a milestone)
- [x] `deploy/docker-compose.yml`: Postgres 16 with pgvector, the coordinator, optional Ollama profile
- [x] `zentri --version`, `zt --version`, and `zentri-server -version`. The server also serves `/healthz` and `/readyz`.
- [x] End-to-end test `scripts/e2e-m0.sh`: compose up, `/readyz` ready, pgvector installed, binaries print versions
- [~] The CI step that builds the core with `ee/` removed (ADR-0002) lands with the first `ee/` code, since `ee/` holds no code yet.
- [~] Cosign keyless signing is configured but commented out until the owner approves publishing.
- [x] CI runs on GitHub in the private repository `zentri-repo/zentri`. The first run on `main` failed in two jobs. golangci-lint v2.15.0 needs Go 1.26, so lint ran on Go 1.26 until M2 raised the floor in `go.mod` to match. The `ci`, `e2e`, and `openshell` workflows passed on `main` at `758e347` on 2026-11-30.
- [x] Code scanning runs since the repository went public on 2026-12-04. CodeQL's `analyze` job passes on `main` at `f355b71`. Its first scan opened 5 high `go/allocation-size-overflow` alerts in `pkg/launcher`, fixed in `ef80716` and closed on 2026-12-05.

Demo: `make build e2e`. The e2e script needs a local Docker engine. A remote Docker context cannot see the bind-mounted init SQL or the `127.0.0.1` ports.

## M1: Coordinator core (done)

Goal: the coordinator stores users, projects, sessions, and file claims, authenticates every caller, and records every change in a tamper-evident log. Design: [ADR-0005](../adr/0005-coordinator-persistence-claims-audit.md).

- [x] Goose migrations, embedded: orgs, projects, users, user_profiles, invites, tokens, sessions, file_claims, notices, audit_log. Mermaid ERD in [`docs/architecture/schema.md`](../architecture/schema.md). `zentri-server migrate up`, `serve`, `audit verify`, and `version`. `-version` still works.
- [x] Token auth per ADR-0003: token kinds, hashed storage, bootstrap admin, invite redeem, one `authorize()` table, log redaction, per-token rate limit. The bootstrap token is printed once to stdout when no token file is given. A test calls every route as eleven kinds of caller against the table.
- [x] `pkg/paths` normalization with table tests and a fuzz test
- [x] File claims: partial unique index, partial grant, TTL, renew on heartbeat, release, holder info, conflict notices, per-session quota
- [x] Sessions: state machine table, heartbeat, abandoned-session sweeper, terminal states release claims and revoke the session token. `waiting_human` releases claims.
- [x] Hash-chained audit log and `zentri-server audit verify`
- [x] OpenAPI 3.1 spec, plus a test that the spec and router match
- [x] `/metrics` (Prometheus) and optional OpenTelemetry traces
- [x] Integration tests against real Postgres: 20 sessions claim one path at once and exactly one wins. TTL expiry with a fake clock. Audit tamper detection. `authorize()` on every route. `make test-integration` starts a throwaway Postgres container when `ZENTRI_TEST_DATABASE_URL` is unset.
- [x] End-to-end test `scripts/e2e-m1.sh`: compose up, bootstrap admin, create project and user, redeem invite, two sessions collide on a claim, audit verify passes and then catches a tampered row
- [x] Least-privilege database roles: Compose migrates as the owner and serves as `zentri_coordinator`, which cannot `DELETE` or change `audit_log`
- [x] Pinned dependencies: goose, client_golang, OpenTelemetry, `x/text`, and `x/time` were held one release behind on Go 1.25. M2 raised the floor to Go 1.26 and lifted every pin ([ADR-0005](../adr/0005-coordinator-persistence-claims-audit.md#pinned-dependencies)).
- [x] The claim rate limit (60 a minute per session) was counted in memory per coordinator process. M8 slice C moved it to Postgres, so every coordinator on one database counts one limit.
- [x] CI passed on `main` at `758e347` on 2026-11-30.

Demo: `make build test test-integration lint e2e`, or follow the quickstart in the README with `make dev` and `curl`.

## M2: Intent dedup (done)

Goal: every task is compared with existing work before an agent runs, and two identical starts cannot both win. Design: [ADR-0006](../adr/0006-intent-pipeline.md).

- [x] Raise the Go floor to 1.26 (owner approved 2026-11-24) and lift the M1 pins that were held back
- [x] Migration: `intents` (vector(768), embedding_model, fork_of, ticket_ref, touched_areas, encrypted raw_prompt) and per-project thresholds
- [x] `IntentExtractor`: heuristic (always), plus an LLM extractor on an OpenAI-compatible endpoint with a strict JSON schema
- [x] `Embedder`: openai, ollama (`nomic-embed-text`), and hash (offline). Dimension check at start-up.
- [x] Matching and classification, ranked candidates with reasons, degraded mode, background re-embed
- [x] Same-user and different-user resolutions, forks, escalation notice
- [x] Atomic registration with a per-project advisory lock and a 5 s dedup window. Test: 20 parallel identical starts produce exactly one `new`.
- [x] Labeled dataset `examples/intents/` (97 pairs) and `scripts/calibrate-intents.sh`. Defaults recorded in ADR-0006. Hash and Ollama `nomic-embed-text` were measured. Hash matched 0 of 19 paraphrases, and the docs say so.
- [x] `pkg/launcher` with the `local-dev` launcher (worktree plus tmux, marked insecure)
- [x] CLI: `zt login`, `zt start`, `zt ls`, `zt attach`, `zt status`, `zt done`, with `--json` on read commands and flags for every prompt
- [x] Integration tests against real Postgres and against a fake OpenAI-compatible server. Prompt-injection test: the LLM output tries to set a status, and the schema rejects it.
- [x] End-to-end test `scripts/e2e-m2.sh`: two users start the same ticket, the second sees `active_duplicate` and joins as watcher. A same-user duplicate offers four choices. Offline mode works with no LLM.
- [x] `zt done` keeps the branch. M4 did not automate push or the pull request, because pushing needs a git credential per user ([ADR-0008](../adr/0008-sandbox-launcher-and-merge-check.md), deviation 24). M5 added the opt-in `zt done --push` and `--pr`, which use the user's own git and `gh`.
- [x] A queued intent's owner is told when the work it waits for ends, and `zt start --queued` starts it (M3 slice 2). It never starts by itself, because the coordinator cannot reach the owner's machine ([ADR-0007](../adr/0007-mcp-and-agent-adapters.md), section 12).
- [x] `zt doctor` landed in M4. The coordinator also warns at start-up that the hash embedder catches near-identical wording only.
- [x] The CLI keeps the user token in a `0600` file. M8 slice B added the OS keychain that ADR-0003 prefers ([ADR-0016](../adr/0016-cli-token-storage.md)).
- [~] The OpenAI embedder and the LLM extractor are tested only against fake servers. No hosted model was measured, and none is required.
- [x] CI passed on `main` at `758e347` on 2026-11-30.

Demo: `make build e2e`, or follow the quickstart in the README with `make dev` and `zt`.

## M2.5: Dedup quality (built, target not reached)

Goal: catch duplicates that use different words, without blocking real work. The M2 baseline (97 pairs) caught 0 of 19 paraphrases, and `active_duplicate` recall was 0.46 to 0.50. Owner approved doing this before M3 on 2026-11-25.

- [x] Frozen held-out test set, written before any tuning and never used to fit thresholds (164 pairs in `examples/intents/heldout/`)
- [x] Larger training set (at least 300 pairs) covering paraphrase, same area but different work, same ticket, and re-paste (312 pairs, 349 since 2026-11-28)
- [x] Measure embedders that fit 768 dimensions (native or Matryoshka truncation) on Ollama, plus OpenAI `text-embedding-3-small` if a key is supplied (`nomic-embed-text`, `embeddinggemma:300m`, and `qwen3-embedding:0.6b` cut to 768. No OpenAI key was supplied, so OpenAI was not measured.)
- [~] Measure what is embedded: raw prompt, normalized text, or LLM-extracted summary (raw prompt against normalized text for `nomic-embed-text` and `embeddinggemma:300m`. Raw prompts put more duplicates among the 3 closest, but with the judge they broke the duplicate precision floor, so the embedded text stays normalized. An LLM summary was not measured, because the embedded text stays heuristic.)
- [x] Optional LLM judge over the top candidates, only when an LLM is configured, with a strict schema and the same injection defenses as the extractor
- [x] New defaults chosen on the training set, reported on the held-out set, recorded in ADR-0006 (`judge_cosine` 0.4 semantic and 0.3 hash, the other thresholds unchanged. The documented local setup is `embeddinggemma:300m` with the `qwen3:4b-instruct` judge. The offline default stays `hash` with no LLM. On 2026-11-25, at the defaults, each judge setup missed a training precision floor by one pair, and `nomic-embed-text` missed both, as ADR-0006 records. On 2026-11-28, with ticket roles and 349 pairs, the documented setup kept both floors at the 5 s default, because many of its judge calls time out.)
- [~] Target: `active_duplicate` precision ≥ 0.95 and recall ≥ 0.80 on the held-out set with a local model. If no local setup reaches it, report the best one and the gap. Not reached. On the fresh held-out set (`heldout-v2/`), the documented setup scored 0.879 and 0.558 at the default 5 s timeout, and 0.911 and 0.788 at 25 s, from 0.857 and 0.231 without the judge. On the first set, now seen, it scored 0.929 and 0.260 at 5 s, and 0.971 and 0.660 at 25 s. The best measured result, 25 s on the fresh set, is 0.039 short on precision and 0.012 on recall. A ticket named in passing with no known cue still makes 3 false duplicates or false finished work on the fresh set, in every setup. ADR-0006 has the tables.

Owner decisions, 2026-11-25: `claude` stays the default agent. A prompt visible in local `ps` is acceptable for the `local-dev` launcher.

Owner decisions, 2026-11-28:
- A ticket counts toward `active_duplicate` or `already_done` only when it is the task's main subject. A ticket named in passing does not decide.
- Work that covers part of a finished task is `partial_overlap`, not `already_done`, so real work is never blocked.
- `embeddinggemma:300m` stays the documented local embedder, with the note about Google's Gemma terms. The code default stays `nomic-embed-text`.
- Hosted models are not measured until the owner supplies keys.

Follow-up:
- [x] Apply both labeling rules to the training set and to the code (ticket role: primary or mentioned). The training labels already followed the finished-work rule, and two pairs were re-kinded as `incidental_ticket`. A ticket decides only when it is the task's primary ticket, and the LLM extractor may only demote one ([ADR-0006](../adr/0006-intent-pipeline.md#ticket-roles)).
- [x] Training pairs for the shapes the held-out set exposed: incidental tickets, `symptom_vs_fix`, `story_vs_code` (37 new pairs, 349 in all)
- [x] Judge timeouts between 5 s and 25 s, measured on the training set, chosen under the 30 s write limit (5, 10, 15, and 25 s. Only 5 s kept both precision floors, and only because many of its judge calls time out, so the default stays 5 s. Every value kept p95 under 30 s.)
- [x] A second frozen held-out set from a fresh writer, because the first set's misses informed these changes. Both sets are reported. (174 pairs in `examples/intents/heldout-v2/`)

## M3: MCP and agent adapters (done)

Goal: parallel sessions are told, while they work, when their edits, plans, or new public code overlap. [ADR-0007](../adr/0007-mcp-and-agent-adapters.md) records the design and both slices as built.

- [x] MCP server (Streamable HTTP plus stdio shim) with every tool, and notices piggybacked on each response. `POST /mcp` and the `zentri mcp` shim serve all nine tools of ADR-0007 section 4, each through the same `authorize()` actions as REST, with the digest on every result. `tools/list` is 4,754 bytes of tool JSON. M5 slice A added its four tools. The tool JSON is now 7,628 bytes through the shim, and the whole `tools/list` result grew from 4,900 to 7,774 bytes ([ADR-0009](../adr/0009-questions-decisions-approvals.md#as-built)).
- [~] Claude Code, Codex, and OpenCode kits, verified against each tool's current docs. All three kits are built and re-checked against the docs and source. The Claude Code kit passes `claude plugin validate --strict` and `scripts/e2e-m3.sh`. Codex and OpenCode were not installed, so neither kit has run in its agent.
- [x] Git pre-commit hook. It runs the repo's own hook first, claims the staged paths, warns about held ones, sends a cumulative snapshot (numstat, changed public symbols, and the patch), and fails open after 5 s. A held path warns and does not block, by owner decision. The M4 check is the gate.
- [x] Plans and session diffs: `zentri_submit_plan` and `zentri_get_session_diff`, insert-only `plans` and `session_snapshots`, the secret scan on both, and `overlap_plan` on files, symbols, and summary embeddings
- [x] Live overlap detection and the public symbol index. TS, TSX, JS, and Python use gotreesitter, Go uses `go/parser`, and SQL uses regexes, all with `CGO_ENABLED=0`, which `make build` checks. Exact matches raise `overlap_symbol`, and `pg_trgm` near matches raise `symbol_near_duplicate`.
- [x] Near-duplicate threshold calibrated on 240 labeled name pairs and scored on 200 frozen held-out pairs (`examples/symbols/`, `scripts/calibrate-symbols.sh`). 0.63 reached precision 0.710 [0.611, 0.792] and recall 0.660 [0.563, 0.745] on the held-out set. Name trigrams miss synonyms and flag antonym prefixes and versions ([ADR-0007](../adr/0007-mcp-and-agent-adapters.md#calibration)).
- [x] Doc-text similarity for near-duplicate symbols (ADR-0007, 10.7). M8 slice D built it differently, as [ADR-0017](../adr/0017-doc-text-near-duplicate-symbols.md) records: offline by default, and with no background job.
- [x] Queued intents get `intent_unblocked`, and `zt start --queued` starts one. Nothing starts by itself.
- [x] `zt upload`: at most 50 MiB into `<worktree>/.zentri/uploads/`, refusing symlinks and paths outside the worktree
- [~] Terminal ergonomics kit in `integrations/terminal/` (not `adapters/terminal/`, because `adapters/` is embedded in the CLI). shellcheck and a smoke test with stub tools pass. No real tmux, WezTerm, PowerShell, or clipboard has run it.
- [x] `edits_fail_open` sits in a `0600` state file next to the session token, not in the worktree. In local-dev this is defense in depth only, and M4 bakes it into the sandbox.
- [x] CI passed on `main` at `758e347` on 2026-11-30.

Demo: `make build e2e`. `scripts/e2e-m3.sh` runs two sessions through the real shim and kit: a denied edit, a shell write caught afterwards, overlapping plans and symbols, a diff read, an upload, a queued intent that unblocks, and an outage.

## M4: Sandboxing and enforcement (done)

Designed in [ADR-0008](../adr/0008-sandbox-launcher-and-merge-check.md). Slice order: ADR, `/metrics` token, `zt doctor`, merge check endpoint, Action and the collision scenario, App adapter, `openshell` launcher, docs.

- [~] `openshell` launcher through the CLI, per-agent policies, session tokens, heartbeat. A stub agent ran in a real OpenShell v0.1.10 sandbox on macOS with Docker Desktop and on GitHub's `ubuntu-latest` (`make e2e-openshell`). Claude Code has run in one on macOS with Docker Desktop, through the factory runner, with an API key (2026-12-10 and 2026-12-12). Codex and OpenCode have not. The Go SDK prototype is not built, since the SDK is below v1 and breaks its API on purpose (ADR-0008, 3.12).
- [x] `/metrics` requires a token when the coordinator listens beyond localhost (owner approved 2026-11-24)
- [~] GitHub check. The coordinator endpoint, the Action, and an App adapter are built. The Action's script ran against a fake GitHub API and the App against fakes. The App's merge check ran on a real installation on 2026-12-08 and failed an unclaimed pull request, as it should. The Action has not run on GitHub.
- [x] `zt doctor`
- [~] Section 11 collision scenario. `scripts/e2e-m4.sh` passes in `make e2e` with the `local-dev` launcher and a stub agent. It passed in the CI `e2e` job on `main` at `758e347`. The judge's class is set in SQL (ADR-0008, deviation 11).
- [~] Kits as managed config in the sandbox images, with the hooks and `edits_fail_open` out of the agent's reach ([ADR-0007](../adr/0007-mcp-and-agent-adapters.md), 8.2). The e2e showed `/etc` read-only with the stub kit. The three vendor images build. Claude Code has run in its image. Codex and OpenCode have not run in theirs.
- [x] The session token reaches OpenShell as a file outside the workdir (`/var/lib/zentri/session.token`), not through `--env` (ADR-0007, 3.5)
- [x] `zt upload` through `openshell sandbox upload` (ADR-0007, 13.1)
- [x] CI passed on `main` at `758e347` on 2026-11-30, including `make e2e-openshell` in the `openshell` workflow.

Demo: `make demo` plays the collision scenario. `make e2e-openshell` runs a stub agent in a real sandbox.

## M5: Humans in the loop (done)

Owner decisions, 2026-11-29:
- `zt done` refuses to finish a session with uncommitted work and lists the files. Nothing is lost silently.
- Push and PR return as an opt-in `zt done --push` (with `--pr`), in M5.
- Judge timeout stays 5 s (25 s documented as the slower, more thorough setting). Symbol trigram threshold stays 0.63.
- PRD and ADR template skills for agents ship in M5 with their tools (ADR-0007).

Owner decisions, 2026-11-29 (after slice A):
- [x] MCP instructions name the `zentri-prd` and `zentri-adr` skills.
- [x] `zt done --discard` drops an exited sandbox's work after a TTY confirmation (or `--yes`).
- [x] `--pr` targets github.com only; GitHub Enterprise waits for a user request.
- [x] `zt users set-skill` sets a user's skill level (admin, or the user for themself).
- [x] Slice B (Slack bot, model router) is built against a fake Slack until Slack credentials arrive.

Slice order ([ADR-0009](../adr/0009-questions-decisions-approvals.md)):
1. Slice A: questions, decisions, approvals, PRDs, the notification interface, the four MCP tools with REST parity, `zt questions` and `zt decisions`, the template skills, `zt done` with `--push` and `--pr`, and `zt stats`.
2. Slice B ([ADR-0010](../adr/0010-slack-bot.md), [ADR-0011](../adr/0011-model-router.md)), in this order:
   1. The owner decisions above. Done.
   2. Slack identity links, acting as a linked user, and the delivery outbox in the coordinator. Done.
   3. The bot in `integrations/slack-bot`: link, ask for work with the duplicate check, answer questions, and approve or reject decisions, against a fake Slack. Done.
   4. The optional model router, off by default. Done.
   5. `scripts/e2e-m5b.sh` in `make e2e`, and `pnpm` lint and tests in the gate and CI. Done, and CI passed on `main` at `758e347`.

- [x] Questions, PRDs, ADRs, approvals, timeouts. `zentri_ask` returns a pending handle at once, a sweep reminds, escalates, and expires, and a high-risk decision fails its branch in the merge check until a lead other than its proposer approves it. `scripts/e2e-m5.sh` passes in `make e2e`.
- [~] Rephrasing by skill level. The template phrases every question for a `plain` or `technical` reader. The optional `phrase` LLM step is tested against a fake model only.
- [x] Answer reuse at the project's duplicate threshold, with vectors of the same model only. With the offline `hash` embedder it catches near-identical wording only. In `scripts/e2e-m5.sh` the same question with one word added scored 0.953 and was answered from reuse.
- [~] Slack bot (slice B). Link, ask for work with the duplicate check, answer questions, and approve or reject decisions, with identity links, delegated calls, and the delivery outbox in the coordinator. `scripts/e2e-m5b.sh` passes in `make e2e` with the real bot between a fake Slack and the coordinator. One real workspace ran it in Socket Mode on 2026-12-09, for linking and the "Add to Zentri context" shortcut only ([NEEDS.md](NEEDS.md#slack)). No automated test covers Socket Mode, because its client cannot reach the fake, so M6 made HTTP mode the default and Socket Mode opt-in.
- [~] Model router (optional, slice B). Off by default. `scripts/e2e-m5b.sh` shows a typo fix routed to the cheap model, a redesign to the frontier one, and a subscription session to none, with a fake `claude` that records its argv. No real agent has started on a routed model, and the LLM tiebreak ran against a fake model only.
- [x] `zt stats` value metrics, defined in [`docs/architecture/schema.md`](../architecture/schema.md#value-metrics)
- [~] `zt done` refuses uncommitted work; opt-in `--push` and `--pr`. The refusal runs in `scripts/e2e-m5.sh` with `local-dev`. The sandbox status file is tested in Go and has not run in a real sandbox. `--push` is tested against a local bare repository, and `--pr` against a fake `gh` and a fake GitHub API, never real GitHub.
- [x] The `zentri-prd` and `zentri-adr` template skills in every kit
- [x] CI passed on `main` at `758e347` on 2026-11-30, slice A and slice B.

Demo: `make build e2e`. `scripts/e2e-m5.sh` has an agent ask over MCP and a person answer with the CLI, then answers a second agent's similar question from reuse. A high-risk decision blocks its branch until another lead approves it, and its proposer cannot. `zt done` refuses uncommitted work. `scripts/e2e-m5b.sh` has a requester ask for work from Slack and see that it duplicates work in progress, an engineer answer his agent from Slack, and only a lead approve from Slack, while forged and replayed requests get 401 and the outbox retries a failed post. The router gives a typo fix the cheap model and a redesign the frontier one.

## M6: Website, docs, registration (done)

Owner decisions, 2026-11-30 (M5 follow-ups, built in M6 slice C):
- Slack bot defaults to HTTP mode until Socket Mode has run against real Slack.
- `slack_deliveries` rows are pruned after 30 days by the coordinator (a scoped role, not a DELETE grant to the app role).
- Escalations, new watchers and unblocked work notices reach Slack through the outbox.
- Rate limits per Slack user, on top of the bot token's limit.

Slices (parallel, each on its own branch, merged by the lead):
- A. Marketing site (`web/site`) and docs site (`web/docs`) with generated CLI, HTTP, MCP and config references, link check, Lighthouse CI. ADR-0012.
- B. Accounts Worker (`web/accounts`, Workers + D1): sign-up, magic link, optional GitHub OAuth, Turnstile, rate limits, dashboard, admin view, GDPR export/delete, merchant-of-record stub; Ed25519 license keys verified offline by the coordinator; `zt admin license install`. ADR-0013.
  Built on `worktree-agent-af660543fa2c9de5a`: the Worker with magic links, optional GitHub sign-in, Turnstile, HMAC-keyed rate limits, the dashboard, the admin view and CSV, export and delete, a retention cron, and a Paddle webhook stub that only records events; `pkg/license` and the coordinator's license service, routes, and `zt admin license`. `make build test lint` and the CI `accounts` job run 98 Vitest tests and a Playwright sign-up to license download, and `make test-integration` installs a license the Worker's code signed. Nothing is deployed, no email is sent, and no signing key exists, so no license verifies on a real coordinator yet.
- C. Install scripts (sh, PowerShell), GoReleaser dry run (checksums, SBOM, signatures, Homebrew formula, multi-arch GHCR images), deploy-as-code (wrangler, Pages), `docs/plan/DEPLOY.md`; the M5 follow-ups above. ADR-0014.
  Built on `m6c-distribution`: installers with fail-closed signature and checksum checks, a GoReleaser snapshot that `make release-dry-run` checks end to end (a Homebrew cask, since GoReleaser deprecated formulas), gated `release.yml` and `deploy-web.yml`, and [DEPLOY.md](DEPLOY.md). The M5 follow-ups merged from `m6c-slack-followups`: `6542af8` (HTTP default), `db3cfbb` (30-day prune), `06a3c8c` (intent notices), `aeadbd9` (per-user limit), and `6e998f8` (e2e). Nothing is published or deployed. CI passed on `main` at `758e347`, and the release and deploy workflows have never run.
Nothing is deployed, published, or pointed at DNS without the owner's approval.

- [x] Marketing site, docs site with generated references, accounts Worker, install scripts, release dry run, `DEPLOY.md`. All merged, and CI passed on `main` at `758e347` on 2026-11-30. Nothing is deployed or published.
- [x] Slice A: the marketing site (`web/site`) and the docs site (`web/docs`), with the CLI, server CLI, MCP tools, configuration, environment, and metrics references generated by `go test` (`make docs-gen`), the HTTP API reference rendered from `openapi.yaml`, Pagefind search, a link check, WCAG 2.2 AA checks in light and dark mode, and Lighthouse CI at 95 or more ([ADR-0012](../adr/0012-website-and-docs.md)). `make build test lint` and the CI `web` job run them. Nothing is deployed.
- [x] After slice B merges, run `make docs-gen` and commit any reference page it rewrites. Slice B merged main and regenerated the CLI reference with `zt admin license`. `go test` fails if a page goes stale again.

## M7: Launch readiness (done)

Plan, 2026-11-30. The owner's open M6 questions stay open. Until answered, M7 keeps the safe default: placeholders stay, the launch post is `noindex`, pricing stays undecided, nothing is published.

Slices (parallel, each on its own branch, merged by the lead):
- A. Security review. Walk every THREAT_MODEL row and every Section 9 control, confirm each mitigation in code and name the test that proves it, add the missing tests and fixes, and record what is deferred with an issue draft in `docs/plan/SECURITY_REVIEW.md`. Fix THREAT_MODEL T6 and T12.
- B. Launch docs. Fix the doc and code contradictions found in M6, bring ROADMAP statuses up to date, add the accounts section to the privacy page, record the `make demo` scenario as a regenerable cast and README GIF, draft the launch post, write the `v0.1.0-rc.1` notes and the owner's launch checklist (`docs/plan/LAUNCH.md`), time the 15-minute quickstart from a clean clone, and wire Apple notarization behind a variable. ADR-0015.
- Lead: Dependabot PRs #1 to #6 after both slices merge.

- [x] Slice A: security review. [SECURITY_REVIEW.md](SECURITY_REVIEW.md) covers T1 to T68 and the Section 9 controls (53 threats implemented, 15 partial, none open without an issue draft), with scan results and 15 issue drafts. A `security` CI job runs gitleaks over the full history, govulncheck and pnpm audit (`make security-scan`), and `make lint` fails when a threat-model row names a test that does not exist.
- [x] Slice B: launch docs, demo GIF, release candidate notes, owner checklist ([LAUNCH.md](LAUNCH.md), [v0.1.0-rc.1 notes](../release/v0.1.0-rc.1.md)).
  - [x] [ADR-0015](../adr/0015-release-candidate-demo-and-notarization.md): the first tag is `v0.1.0-rc.1`, published as a prerelease that skips the tap and the image's `latest`
  - [x] Dated amendments on ADR-0003, 0004, 0006, 0007, 0009, 0010, and 0011 where the code differs, and the stale "lands in Mx" and "CI has not run" claims removed
  - [x] The privacy page's `accounts.zentri.dev` section, written from the Worker's code and marked as a draft pending legal review
  - [x] `make demo-record` records `make demo` as `web/docs/public/demo/collision.cast` and `collision.gif`. The README and the two-engineers guide show the GIF.
  - [x] Launch post draft, served with `X-Robots-Tag: noindex` and kept out of the sitemap and the RSS feed. Its numbers are the measured ones in ADR-0006.
  - [x] [Release notes for `v0.1.0-rc.1`](../release/v0.1.0-rc.1.md) and the owner's [launch checklist](LAUNCH.md)
  - [x] Quickstart timed from a fresh clone on 2026-11-30: 30 seconds of commands from `git clone` to the caught duplicate, with Docker images already pulled. No doc step was wrong.
  - [x] Apple notarization in GoReleaser, off until the owner sets `ZENTRI_NOTARIZE_ENABLED` and the `MACOS_*` secrets ([NEEDS.md](NEEDS.md)). `make release-dry-run` skips it.
- [x] Dependency updates on 2026-11-30. `go.mod` declares `go 1.27.0`, and the server image builds on `golang:1.27`. Dependabot's ollama, Go module, and `download-artifact` v8 bumps landed. pnpm overrides patch form-data, minimatch, and glob in `web/site` and `web/docs`, so the audit allowlist is empty. The `@types/node` 26 bumps were declined, since the sites run on Node 22.
- [x] Site redesign on 2026-12-01: the home page opens with a hero and is organised around what a team gets, with original inline SVG drawings. The other pages got a layout and readability pass with their words unchanged.

CI passed on `main` at `f40a866` on 2026-12-01. What is left is the owner's: the ordered steps in [LAUNCH.md](LAUNCH.md).

## M8: Post-launch hardening (built, slice A target not reached)

Plan, 2026-12-01. Work that needs no owner account, in order of value to users. Each slice ends with code, tests, docs and green CI.

- [~] A. Dedup quality. Close the M2.5 gap (`active_duplicate` precision 0.95, recall 0.80, local model). Fit on the training set only. Both held-out sets have been seen, so a third, fresh held-out set is written before any change and reported once at the end. ADR-0006 records the result, reached or not.
  - [~] Measured on 2026-12-01 and not reached. Held-out v3 (176 pairs, [`examples/intents/heldout-v3/`](../../examples/intents/heldout-v3/)) was written from a spec and committed before any change. Scored once, `embeddinggemma:300m` with the `qwen3:4b-instruct` judge at 5 s reached `active_duplicate` precision 0.905 and recall 0.633, a gap of 0.045 and 0.167. Recall rose to 0.827 on held-out v2 and 0.700 on the first set, from 0.558 and 0.260, but neither set reached 0.95 precision. A check took 5.4 s at the median and 10.8 s at p95 on v3, under the 30 s write budget.
  - [x] The gain came from the model host, not the classifier. Ollama on every core lost 17% to 38% of judge calls at 5 s. Compose now runs it on 4 threads (`OLLAMA_THREADS`) with both models kept loaded, and 3% failed. The thresholds, prompt and `hash` default are unchanged.
  - [ ] What is left. On v3, 4 of the 6 false blocking verdicts came from a ticket named in passing, which the ticket rule decides before the judge reads the pair. Training `already_done` precision is 0.895, under the 0.95 floor that ADR-0006 sets for the defaults, and only thresholds no better than `hash` hold it. [ADR-0006](../adr/0006-intent-pipeline.md#third-calibration-m8-slice-a-2026-12-01) has the tables and what did not help.
- [x] B. OS keychain for the CLI token (ADR-0003's preference). Keychain on macOS, Credential Manager on Windows, Secret Service on Linux, with the `0600` file as the fallback where no keychain exists. Existing file tokens migrate on first use. New ADR.
  - [x] Built on 2026-12-01 with go-keyring v0.2.8 and no cgo ([ADR-0016](../adr/0016-cli-token-storage.md)). `ZENTRI_TOKEN_STORE` is `auto`, `file` or `keychain`. A moved token leaves the file only after the keychain gives it back. `zt login`, `zt status` and `zt doctor` name the store, and `zt logout` removes the token from both. The e2e scripts pin the file store, so they never write to a laptop's keychain.
  - [x] Checked by hand on macOS against a local coordinator: login, the entry under service `zentri`, no token in the config file, migration of a file token, and logout, with no Keychain prompt. Windows and Linux are cross-compiled and vetted, not run.
- [x] C. Shared claim rate limit in Postgres, so several coordinators count one limit.
  - [x] Built on 2026-12-01 ([ADR-0005](../adr/0005-coordinator-persistence-claims-audit.md), decision 2 under Implementation notes, as amended). Migration 00014 adds `claim_rate_buckets`, one token bucket per session. A claim request charges it with one upsert in its own transaction, so concurrent requests on any coordinator queue on the row, and a request that rolls back costs nothing. The 429 `claim_rate_limited` and its message are unchanged, and a restart no longer resets the count.
  - [x] The sweep deletes buckets idle for an hour through `prune_claim_rate_buckets()`, a `SECURITY DEFINER` function owned by `zentri_retention`, so `zentri_app` still holds no `DELETE`. A bucket idle for a minute is full, so the prune never changes a limit.
  - [x] Tested against Postgres under `-race` with two claim services, each with its own pool and clock: one shared budget of 60, a restart that keeps the count, a lagging clock that refills nothing, and 100 concurrent requests that grant exactly 60. A read-then-write version of the charge granted all 100 and failed the test.
- [x] D. Doc-text similarity for near-duplicate symbols, beside the name trigrams.
  - [x] Built on 2026-12-02 ([ADR-0017](../adr/0017-doc-text-near-duplicate-symbols.md)). Two symbols of one kind whose names do not reach 0.63 still raise `symbol_near_duplicate` when the cosine of their doc comments reaches the scorer's threshold. The scorer follows the embedder. With `hash`, the default, and with any model that has no measured threshold, OpenAI included, an offline lexical scorer compares stemmed content words inside the coordinator, at 0.47. `ollama/embeddinggemma:300m` (0.73) and `ollama/nomic-embed-text:v1.5` (0.89) read the docs when they are the configured embedder.
  - [x] Migration 00015 adds `symbol_doc_embeddings`, one vector per project, model, and SHA-256 of the doc text, with no text, and `session_symbols.doc_key`. The snapshot request embeds the docs: at most 200 a snapshot, at most 32 sent to a semantic model, and at most 2 s of the hook's 5. A doc is cut to 300 bytes and needs 3 content words. A failed embed loses no snapshot and logs a count and a reason, never the text. The notice line ends with `(similar doc comments)`, the API adds the optional `doc_similarity`, and the pre-commit hook prints the doc score.
  - [x] Calibrated on 140 labeled doc pairs and scored once on 120 held-out pairs committed before any tuning (`examples/symbols/docs/`, `scripts/calibrate-symbol-docs.sh`). On the held-out set, names alone reached precision 0.375 and recall 0.100. Names or docs reached precision 0.508 [0.386, 0.629] and recall 0.517 [0.393, 0.638] with the lexical scorer, 0.527 and 0.483 with embeddinggemma, and 0.492 and 0.483 with nomic-embed-text. Both sets are built from hard cases. No scorer caught any of the 13 held-out paraphrases, mirrored docs of versions and antonyms raise false notices, and the lexical scorer flagged 0.26% of unrelated held-out pairs, above the 0.1% it was tuned to.
- [x] E. Helm chart in `deploy/helm`, tested on a local kind cluster.
  - [x] Built on 2026-12-02 ([ADR-0018](../adr/0018-helm-chart.md)). `deploy/helm/zentri` is an `apiVersion: v2` chart for Kubernetes 1.35 to 1.37. A `migrate` init container runs `migrate up` as the owner, and the coordinator serves with `--no-migrate` as `zentri_coordinator`, probed on `/healthz` and `/readyz`, one replica with `Recreate`. Secrets come only from a Secret the team made or a value it passes, never a default, and reach the coordinator as read-only files. Postgres is the team's own by default. `postgresql.enabled=true` runs one pgvector Postgres marked for evaluation only, and Ollama is optional and off. Every pod is non-root, with a read-only root file system, no capabilities, seccomp `RuntimeDefault` and no service-account token. NetworkPolicies are an option.
  - [x] `make lint-helm` runs `helm lint --strict` and kubeconform on three sets of values for 1.35, 1.36 and 1.37. `make test-helm` checks the values the chart refuses and the security settings on every pod. `make e2e-helm` installs it on kind 1.37 with an image built from the checkout, checks the role the coordinator serves as, `zt login` and `zt status`, the Postgres NetworkPolicy with and without the policy, and an upgrade that migrates nothing, then deletes the cluster. It runs in CI as its own job. The tools are built with `go install` at pinned versions.
  - [ ] Not done: publishing the chart (OCI to GHCR) waits for the owner ([NEEDS.md](NEEDS.md#decisions)). No managed Kubernetes, managed Postgres, Ingress controller or in-cluster Ollama has run it.

## M9: The software factory

Plan, 2026-12-02. Goal: anyone on the team asks for work, a sandbox runs it without anyone watching, and the result is a pull request that people review. Zentri keeps its rules while it does this: it never holds a credential, every edit is claimed, and the merge check decides. M9 starts after `v0.1.0-rc.1` is tagged and M8 is closed. The slices are ordered by how much trust they add. A to C add no new credential and no new trust boundary. D is the first slice that runs agents unattended. Each slice ends with code, tests, docs, threat model rows and green CI.

Decided by the owner on 2026-12-02:
- Unattended runs use provider names only. A project may enable a service provider, but only after a lead opts in, and it has a cap and an expiry. Subscriptions never run unattended ([ADR-0019](../adr/0019-factory-runner.md)).
- By default a person starts each run. Only triggers a lead lists can start work by themselves, and that list expires.
- The auto-merge decision is split. Core publishes an eligibility check and GitHub performs the merge. Policy rules per path, by several approvers, or with separation of duties are `ee/` ([ADR-0002](../adr/0002-open-core-boundary.md)).
- The knowledge base indexes only documents a person adds on purpose. It does not ingest Slack or meeting transcripts in bulk.

- [~] A. Structured pull request report. `zt done --pr` writes the pull request body from data the coordinator already holds:
  - the plan and its decisions with their risk,
  - claimed files, changed public symbols and overlaps,
  - questions with their answers, and the route and model used.

  Optional sections take benchmark or budget results, a security scan summary, and screenshots from `zt upload`. The report also carries a machine-readable `risk: low|high` label. The label never says less than the session's highest decision risk, the keyword floor of ADR-0009 §4.2, or the claimed paths. Secret scan on the whole body. The GitHub App adapter can render the same report.
  - [x] Built on 2026-12-02 ([ADR-0020](../adr/0020-pull-request-report.md)). `GET /v1/sessions/{id}/report` reads the intent, the latest plan and snapshot, every claimed path, decisions, questions with answers, overlap notices and the route in one repeatable-read transaction. It is readable by the session itself and by project viewers and above, but not by a peer session. The label is `high` when a decision is high, or when the ADR-0009 keyword floor matches the plan or the words of a changed, claimed or planned path. Each reason is worded by the coordinator. An attention list names what to settle before merging. The markdown starts with `<!-- zentri:report v1 session=… risk=… -->`, escapes free text, stops `@` mentions, caps its lists, cuts at 60,000 bytes, and is secret-scanned field by field and again whole. `zt done --pr` uses it as the body and falls back to the one-line body, with a warning, when the read fails.
  - [ ] Not done: the GitHub App rendering and the optional sections (benchmarks or budget, security scan, `zt upload` screenshots). The coordinator holds none of that data yet.
- [~] B. Triggers. A lead defines triggers per project, and each one registers an intent through the normal dedup pipeline:
  - cron schedules, for example nightly performance, security, cleanup and docs sweeps;
  - signed webhooks, for example an issue labelled or an alert fired;
  - a Slack channel.

  A trigger intent is stored `queued` and starts only as ADR-0019 allows. A duplicate of open work joins it and starts nothing. Webhooks need a per-trigger HMAC secret. A run's own pull request never matches a trigger that would start it again. New ADR.
  - [x] Built on 2026-12-04 ([ADR-0021](../adr/0021-triggers.md)). Leads define triggers with `zt trigger create` or the API, and viewers read them with their latest firings. A firing registers through `intents.Register` as the trigger's owner, marked `via: trigger`, so a duplicate of open work joins it and a new intent waits `queued`. A schedule is five-field cron in UTC and fires a minute once across coordinators. `POST /v1/hooks/{id}` checks GitHub's `X-Hub-Signature-256` against the trigger's own key, sealed with the data key and shown once, and records each delivery ID once. Event and label filters, an hourly cap, and a skip when the owner is no longer a lead. A `zentri/` branch or the report marker is skipped as the run's own work. Outside text is cut to 4,000 bytes and placed below the lead's prompt, marked as a description, never instructions. Threats T70 to T74.
  - [ ] Not done: the Slack bot does not subscribe to channel messages yet, so Slack triggers never fire. The coordinator route (`POST /v1/integrations/slack/trigger-messages`, bot token only) is built and tested. No real GitHub repository has sent a delivery.
- [x] C. Auto-merge eligibility and budgets. A second check, `zentri/automerge-eligible`, is off by default. It passes only when every one of these holds:
  - the merge check is green and every edited file was claimed;
  - there are no unresolved overlaps and no high-risk decision;
  - slice A's label is `risk: low`;
  - every budget in `zentri.budgets.yml` passes. CI reports each metric to the coordinator, for example bundle size, p95 latency or frame time.

  The team makes the check required and turns on GitHub's native auto-merge. Zentri never holds merge rights. A signal that says high risk always wins over one that says low. Every eligibility verdict is audited. In `ee/`: per-path rules, budgets per path, several agent reviewers, and separation of duties. New ADR.
  - [x] Built on 2026-12-04 ([ADR-0022](../adr/0022-automerge-eligibility.md)). `POST /v1/projects/{id}/automerge-check` runs the merge check, reads the session's report, and fails on any one of ten rules: off, merge check, no session, high risk, a high-risk decision in any status, any overlap notice, any attention item, a change to `zentri.budgets.yml` or `.github/`, a missing value, or a broken budget. Off, it still computes and fails, never neutral. A lead sets budgets with `zt automerge budgets` from `zentri.budgets.yml`; the coordinator keeps them and never reads them from a pull request. CI reports values with a new `budgets:report` token through the `budgets` action; every value is kept and the worst decides. Each verdict and report is audited. The Action gains `check: automerge`. Threats T75 to T80.
  - [x] GitHub App on 2026-12-06: `-automerge-check true` posts `zentri/automerge-eligible` with the App's own wording, and Re-run (`check_run.rerequested`) reruns either check.
  - [ ] Not done: no real repository has run it. `ee/` rules are not started.
- [~] D. Factory runner ([ADR-0019](../adr/0019-factory-runner.md)). The parts:
  - `zentri runner` pulls dispatched intents and runs them in OpenShell with `--no-keep` and a headless agent.
  - A new `zt_r_` runner token, and dispatch through `zt dispatch` or a Slack button.
  - Auto-dispatch for triggers a lead lists, with an expiry.
  - Providers resolved in this order: the user's own, then the project's service provider, then refuse.
  - Wall-clock, concurrency and daily caps.
  - Push through a git provider. The GitHub App opens the pull request with slice A's report.

  Needs a runner host, a test API key provider and the test GitHub App ([NEEDS.md](NEEDS.md)).
  - [x] D1 built on 2026-12-05 ([ADR-0019](../adr/0019-factory-runner.md#d1-as-built)). Admins register runners with a `zt_r_` token that `zt runner register` writes to a 0600 file. `zt dispatch` approves a queued intent and resolves its provider: the owner's mapping, then the project's capped, expiring service provider, else `no_provider`. Leads set the git provider, the service provider and auto-dispatch triggers with `zt runner settings set`. The coordinator leases one run at a time per runner, enforces the 2-hour deadline, 3 concurrent and 20 daily runs, lapses approvals after 24 hours, and requeues lost or `needs_human` runs. Threat rows T81 to T86.
  - [x] D2 built on 2026-12-06 ([ADR-0019](../adr/0019-factory-runner.md#d2-as-built)). `zentri runner run --config FILE` leases runs, runs the agent headless in OpenShell with a fetch-only policy, brings the branch home, pushes it from a separate push sandbox that alone holds the git provider, and reports `done`, `failed` or `needs_human`. Finish takes only the session's own branch.
  - [x] D3 built on 2026-12-06 ([ADR-0019](../adr/0019-factory-runner.md#d3-as-built)). A run that finishes `done` or `needs_human` with its branch queues its pull request; the GitHub App leases it with a `runs:pr` token, opens it from the session's branch with the report as its body (a draft when the run needs a person or the report lists something to settle), and acks it. The owner gets `run_pr_opened` with the link.
  - [x] Slack Dispatch button built on 2026-12-06 ([ADR-0019](../adr/0019-factory-runner.md#slack-dispatch-as-built)). A linked Slack user's queued request, in a project a runner serves, sends the leads `intent_queued` with a Dispatch button; a press dispatches as that lead. The requester's `run_pr_opened` shows a link to the pull request.
  - [x] Runner guide and Helm option on 2026-12-08 ([ADR-0019](../adr/0019-factory-runner.md#runner-guide-as-built)). The [runner guide](../../web/docs/src/content/docs/guides/factory-runner.md) sets up a runner on a Linux VM with `examples/runner/` (its config, which a test loads, and a systemd unit). The Helm chart runs no runner pod; its NetworkPolicy lets a runner subnet in through `ingressFrom`, rendered in CI by `ci/runner-values.yaml`.
  - [x] Real runs on 2026-12-10 and 2026-12-12: a runner on macOS with Docker Desktop ran Claude Code in OpenShell with an API key, pushed the branch to a private test repository, and the real App opened the pull request.
  - [ ] Not done: no Linux VM or systemd unit has run the runner, and no one has pressed the Dispatch button in a real Slack workspace.
- [~] E. Workflow skills and the retro loop. `zentri-plan`, `zentri-implement` and `zentri-review` skills go into every kit, beside `zentri-prd` and `zentri-adr`. They are wired to `zentri_submit_plan`, and review runs in subagents before the pull request. After a run, an opt-in retro step reads the session's snapshots, questions, refused claims and failed checks, and opens a pull request that changes the skills. Nothing changes a skill without review. `zt stats` tracks repeat questions and refused claims per skill version.
  - [x] E1 built on 2026-12-07 ([ADR-0023](../adr/0023-workflow-skills-and-retro.md)). The three skills ship in every kit, and a test checks that each tool they name exists. A repository may commit `zentri/skills/<name>/SKILL.md` to replace or add a skill; `zt start` reads them from `HEAD` as git objects and refuses a bad one by name before it registers. Each session records `skills_version`, the hash of its skill set (migration 00022), and `zt stats` shows sessions, repeat questions and refused claims per version. Threats T89 to T91.
  - [x] E2 built on 2026-12-07 ([ADR-0023](../adr/0023-workflow-skills-and-retro.md#e2-as-built)). A lead turns retro on with `zt retro enable`. A runner session that ends `done` or `needs_human` with at least one signal queues one retro intent, at most 5 a project a day and never for a retro (migration 00023). The retro reads a digest of the session, at most 16 KiB with each text cut to 1,000 bytes, quoted as data. The runner pushes only commits confined to `zentri/skills/` whose skills pass the override check, else it reports `failed`. Its pull request is a draft whose body holds IDs and counts only, and the auto-merge check protects `zentri/skills/` and `adapters/skills/`. `zt retro session` prints the digest to the owner or a lead, and `zt stats` counts `retros_opened`. Threats T92 to T95.
  - [ ] Not done: repo-local overrides do not reach runner or sandbox sessions, which run the image's template skills and record their version. Local Codex records no version. No real runner has run a retro, and the runner e2e script does not cover one.
- [~] F. Curated knowledge base. `zentri_search_context` over:
  - accepted decisions, answered questions and PRDs;
  - documents a member adds with `zt context add` or from Slack with an explicit action.

  Every document passes the secret scan and redaction before indexing, is scoped to one project, and keeps its author and its audit row. A per-session context budget limits how much is injected, and `zt status` shows what went in. Bulk ingestion from Slack, Teams, Google Docs or meeting transcripts is not built. New ADR.
  - [x] F1 built on 2026-12-07 ([ADR-0024](../adr/0024-curated-knowledge-base.md)). `zentri_search_context` and `zt context search` rank a project's accepted decisions, answered questions, latest PRDs and documents in one union query, by cosine when the model matches and by trigrams otherwise. `zt context add | ls | show | rm` manage documents of at most 64 KiB, redacted before they are stored or embedded, with their author and a `context.add` or `context.remove` audit row. Engineers add; the author or a lead removes. PRD revisions gain embeddings (migration 00025). Threats T96 to T99.
  - [x] F2 built on 2026-12-07 ([ADR-0024, F2 as built](../adr/0024-curated-knowledge-base.md#f2-as-built)). Each session may receive a project-set number of bytes of knowledge-base results, 64 KiB by default, 0 to 1 MiB, set by a lead with `zt context budget set`. Results are a ranked prefix that fits, with a note when the budget held some back, and a spent session is answered without a search. The charge is locked per session. `zt status` shows bytes used and the items served, and `GET /v1/sessions/{session_id}/context-usage` serves them to the owner, viewers and above, and the session itself. Migration 00026. Threats T100 to T103.
  - [x] F3 built on 2026-12-09 ([ADR-0024, F3 as built](../adr/0024-curated-knowledge-base.md#f3-as-built)). The Slack message shortcut "Add to Zentri context" adds one message's text to a project a linked engineer picks, with a one-line title. The body starts `Added from Slack by @<handle>.` and holds no Slack IDs, channel or timestamps. The text waits in the bot's memory for 15 minutes, for its author only, and is never logged. A body over 64 KiB is refused, never cut. `context.add` joins the bot's allowlist, so a requester is still refused. Threats T110 to T112.
  - [x] Real Slack (2026-12-09): a real workspace ran the shortcut in Socket Mode. The document read `Added from Slack by @roberto.` and the message, with no Slack IDs, the audit row named the engineer, and the request log showed `via=slack`.
  - [ ] Not done: chunking and a re-embed sweep.
- [~] G. Factory metrics. `zt stats` gains:
  - lead time from request to pull request to merge;
  - auto-merged against human-merged pull requests;
  - human review minutes, runs per request, outcomes;
  - runs by provider kind.

  Spend reports across projects stay `ee/`.
  - [x] Built on 2026-12-07 ([ADR-0025](../adr/0025-factory-metrics.md)). Sessions keep the runner's outcome (`run_outcome`, backfilled from the audit log). With its `runs:pr` token, the GitHub App reports each run pull request's state after every `pull_request` action, and people's reviews, to `POST /v1/integrations/github/pull-requests/events`: times, `auto_merge`, the merger's account kind and review IDs, never text. The coordinator keeps only pull requests it queued, orders states by GitHub's `updated_at`, treats a merge as final and keys reviews by ID, at most 200 a pull request (migration 00027). `zt stats` and the stats API gain `factory`: runs, requests, outcomes and provider kinds; pull requests by status; request to pull request to merge as median and 90th percentile; auto, human and other merges; and human review, defined as wall-clock time from ready for review to the last approval before merge. A GitHub number the App has not reported is `null` and prints as unavailable. Threats T104 to T109.
  - [x] Smoke test (2026-12-08): a real installation on `zentri-repo/zentri-smoke` opened a runner pull request and reported its open, an approval, and a human merge through a Cloudflare Tunnel. `zt stats` showed 1 human merge, merged with approval, and all three lead times. The runner was played through the API, since no OpenShell host was available, so the agent claimed no file and the merge check failed with `unclaimed`, as it should. The test found that the opener token needs `contents: read`; without it GitHub answers 422.
  - [ ] Not done: pull requests merged before the App reports have no merge facts; nothing backfills from GitHub's API.
  - [x] Runner pull request titles: the intent's summary, else the first line of the session's latest plan, with the ticket in front, redacted, at most 120 characters, else the branch. The LLM extractor's summary is now redacted before it is stored ([ADR-0019](../adr/0019-factory-runner.md#deviations), T113).

## Easy start (built, in v0.2.0)

- [x] `zt quickstart`, `zt new` and `zt demo`, with three starter projects ([ADR-0026](../adr/0026-one-command-start.md)). `scripts/e2e-quickstart.sh` runs all three against a real coordinator in Docker.
- [x] A five-step quickstart, a page of starter projects and ideas, and the by-hand setup on its own page.
- [x] A guide for [adding Zentri to an existing project](../../web/docs/src/content/docs/guides/existing-project.md). Its solo steps ran on a copy of a real JavaScript project on macOS (2026-12-13), with a shell in place of the agent.
- [ ] Follow the published quickstart with a real Claude Code session, on macOS and on Linux, before the team trial.
- [ ] A setup step that installs dependencies in each new worktree ([ADR-0027](../adr/0027-worktree-setup-step.md)). Designed, not built.

## Joining, console and phone

Three accepted designs: [ADR-0028](../adr/0028-zt-join-and-browser-sign-in.md), [ADR-0029](../adr/0029-admin-console-and-token-usage.md) and [ADR-0030](../adr/0030-phone-app.md). Only the first item is built. The order:

- [x] `zt join` with the Authorize page and the welcome, signing in with an invite code (2026-12-13, after v0.2.0, so no release has it yet). `scripts/e2e-join.sh` runs it against a real coordinator with curl as the browser, and the pages were checked by hand in Chromium. Nobody outside the project has used it.
- [ ] A trial on a small real project, joined with `zt join`.
- [ ] GitHub sign-in limited to the organization, the superadmin role, removing a person, and renewing by signing in again.
- [ ] Console with a left sidebar: live overview, task timeline, line charts of interactions, My work, people and the activity log for superadmins, and pull requests from developer sessions.
- [ ] Phone app: what waits for you, answers, approvals with a passkey, requests, My work, and notifications.
- [ ] A one-command demo of all of it, with its sample data labelled.
- [ ] A trial with a team.
- [ ] Token usage from Claude Code, then Codex, and joining from Slack.

## Known limitations and stubs

Everything below is true of `main` at `v0.2.0`. Each item links where it is tracked.

Never run against the real service:
- One real Slack workspace has run the bot, in Socket Mode, for linking and the F3 shortcut only (2026-12-09). HTTP mode, slash-command requests, questions, decisions and deliveries are tested against a fake Slack only. Socket Mode stays opt-in ([ADR-0010](../adr/0010-slack-bot.md)).
- The merge check has run on GitHub through the App only, on one private test repository (2026-12-08). The Action ran against a fake GitHub API, and no repository has run the auto-merge check ([ADR-0008](../adr/0008-sandbox-launcher-and-merge-check.md), [ADR-0022](../adr/0022-automerge-eligibility.md)).
- Claude Code is the only vendor agent that has run in a sandbox, on macOS with Docker Desktop and an API key. Signing in with a subscription inside a sandbox is untested. The Codex and OpenCode kits have never run in their agents, in or out of a sandbox.
- No Linux VM has run the factory runner, and its systemd unit is untested.
- No team outside the project has used Zentri.
- `zt done --push` ran against a local bare repository, and `--pr` against a fake `gh` and a fake GitHub API.
- The OpenAI embedder, the LLM extractor, the `phrase` step, and the model router's tiebreak ran only against fake model servers. No hosted model was measured.
- The accounts Worker is deployed at `accounts.zentri.dev` (2026-12-04). No end-to-end sign-up through real email and Turnstile is recorded, and GitHub sign-in and Paddle are not set up.
- The CLI's token store has run against the macOS Keychain only. The Windows Credential Manager and Linux Secret Service backends are cross-compiled and vetted, and their behaviour is go-keyring's ([ADR-0016](../adr/0016-cli-token-storage.md)).

Built as a stub or with a known gap:
- Dedup quality is below its target. On the third held-out set, scored once on 2026-12-01, the documented local setup reached `active_duplicate` precision 0.905 and recall 0.633 at the default 5 s judge timeout, against 0.95 and 0.80. Offline matching with the `hash` embedder catches the same ticket and near-identical wording only ([ADR-0006](../adr/0006-intent-pipeline.md)).
- The Paddle webhook records events and takes no action. `pkg/license/keys.go` holds the owner's key from the 2026-12-03 ceremony; and the accounts Worker that issues licenses is deployed ([ADR-0013](../adr/0013-accounts-and-license-keys.md) section 12). A revoked license keeps working on an offline coordinator until it lapses.
- `ee/LICENSE` is a placeholder. It is not in force until the owner approves the wording. The CI step that builds the core with `ee/` removed waits for the first `ee/` code.
- macOS binaries are not notarized. Notarization is wired in and off until the owner turns it on ([ADR-0015](../adr/0015-release-candidate-demo-and-notarization.md)). The cask clears the quarantine attribute, and a binary downloaded with a browser is blocked by Gatekeeper.
- The recorded demo is offline. It uses a fake `claude`, a fake `tmux`, and a fake GitHub API, and sets ben's intent to `active_duplicate` in SQL in place of the LLM judge.

Waiting on the owner ([NEEDS.md](NEEDS.md), [LAUNCH.md](LAUNCH.md)):
- The launch post is a `noindex` draft, and pricing is undecided.

Build notes:
- GoReleaser v2.20.3 needs Go 1.27.4, which `go run` fetches through `GOTOOLCHAIN`.
- A plain `go build` of the CLI outside `make` links every gotreesitter grammar. `make` and the release config pass the four-grammar `GO_TAGS`.
