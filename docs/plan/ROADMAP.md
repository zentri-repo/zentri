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
- [~] CI runs on GitHub in the private repository `zentri-repo/zentri`. The first run on `main` failed in two jobs. golangci-lint v2.15.0 needs Go 1.26, so lint ran on Go 1.26 until M2 raised the floor in `go.mod` to match. Code scanning is unavailable on a private repository, so CodeQL skips itself while the repository is private. The fixes have not run on GitHub yet.

Demo: `make build e2e`. The e2e script needs a local Docker engine. A remote Docker context cannot see the bind-mounted init SQL or the `127.0.0.1` ports.

## M1: Coordinator core (done locally)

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
- [~] The claim rate limit (60 a minute per session) is counted in memory per coordinator process. That is enough for the single-coordinator v0.1 deployment. Owner deferred a shared limiter on 2026-11-24.
- [~] CI has not run the M1 commits on GitHub yet. They are local until the owner pushes.

Demo: `make build test test-integration lint e2e`, or follow the quickstart in the README with `make dev` and `curl`.

## M2: Intent dedup (done locally)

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
- [~] `zt done` keeps the branch and prints the `git push` command. Automated push and pull request land in M4.
- [~] A queued intent does not start by itself when the work it waits for ends. That lands with the agent adapters in M3.
- [~] `zt doctor` lands in M4. Until then the coordinator warns at start-up that the hash embedder catches near-identical wording only.
- [~] The CLI keeps the user token in a `0600` file. The OS keychain that ADR-0003 prefers is deferred.
- [~] The OpenAI embedder and the LLM extractor are tested only against fake servers. No hosted model was measured, and none is required.
- [~] CI has not run the M2 commits on GitHub yet. They are local until the owner pushes.

Demo: `make build e2e`, or follow the quickstart in the README with `make dev` and `zt`.

## M2.5: Dedup quality (in progress)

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

## M3: MCP and agent adapters

- [~] MCP server (Streamable HTTP plus stdio shim) with every tool, and notices piggybacked on each response. Slice 1 ships `POST /mcp`, the `zentri mcp` shim, seven tools, and the digest on every result. `zentri_submit_plan` and `zentri_get_session_diff` need plans and snapshots, which come in slice 2 ([ADR-0007](../adr/0007-mcp-and-agent-adapters.md#slice-1-as-built)).
- [~] Claude Code, Codex, and OpenCode kits, verified against each tool's current docs. All three kits are built and re-checked against the docs and source. The Claude Code kit passes `claude plugin validate --strict` and `scripts/e2e-m3.sh`. Codex and OpenCode were not installed, so neither kit has run in its agent.
- [x] Git pre-commit hook. It runs the repo's own hook first, claims the staged paths, warns about held ones, and fails open after 5 s. The snapshot upload comes with `zentri_get_session_diff` in slice 2.
- [ ] Live overlap detection and the public symbol index (tree-sitter for TS, JS, Python, and Go, with a regex fallback)
- [ ] `zt upload`, terminal ergonomics kit

## M4: Sandboxing and enforcement

- [ ] `openshell` launcher (CLI first, Go SDK prototype), per-agent policies, session tokens, heartbeat
- [ ] `/metrics` requires a token when the coordinator listens beyond localhost (owner approved 2026-11-24)
- [ ] GitHub check (App and Action)
- [ ] `zt doctor`
- [ ] Section 11 collision scenario passes in CI

## M5: Humans in the loop

- [ ] Questions, PRDs, ADRs, approvals, rephrasing by skill level, answer reuse, timeouts
- [ ] Slack bot
- [ ] Model router (optional)
- [ ] `zt stats` value metrics

## M6: Website, docs, registration

- [ ] Marketing site, docs site with generated references, accounts Worker, install scripts, release dry run, `DEPLOY.md`

## M7: Launch readiness

- [ ] Security review against the threat model, launch post, README demo GIF, v0.1.0 release candidate notes, owner checklist

## Known limitations and stubs

- `ee/LICENSE` is a placeholder. It is not in force until the owner approves the wording.
- Release publishing (GHCR, Homebrew, signatures) is configured but disabled until the owner approves.
- The `zentri.dev/zentri` vanity import path does not resolve until `zentri.dev` serves a `go-import` meta tag.
