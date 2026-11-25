# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Dedup quality (M2.5), recorded in ADR-0006:
  - An optional LLM judge. When `ZENTRI_LLM_BASE_URL` is set, the judge reads the incoming prompt next to each of the 3 closest candidates whose cosine is in [`judge_cosine`, `duplicate_cosine`) and answers `same`, `overlap`, or `different` through a strict one-key JSON schema. A `same` is asked again with the texts swapped, and the second answer stands, which removed 4 of a small model's 10 false duplicates on the training set. A ticket on both sides and a near copy decide without it. The judge reads raw prompts, so it runs only when `ZENTRI_DATA_KEY_FILE` is set, and only on tasks stored with that key. The coordinator warns at start-up when the judge step is set without the key. Both texts are marked untrusted, look-alike tags are neutralized, and a text over 4 KiB is not judged. A failed call keeps the threshold verdict and stops the judge for that check, and the whole judge step gets at most 3 model timeouts. With no LLM configured nothing changes.
  - A duplicate found only by the judge offers `run_anyway` and has no default choice, so `zt start --yes` never joins on a misread.
  - Migration `00003_judge_cosine.sql`: a per-project `judge_cosine` threshold.
  - `ZENTRI_LLM_STEPS` (`judge`, `extract`, or both) and `ZENTRI_LLM_REASONING_EFFORT`.
  - Ollama embedders take any model with a 768-dimension output or Matryoshka truncation. `deploy/.env.example` documents `embeddinggemma:300m` with the `qwen3:4b-instruct` judge.
  - `zentri-server intents calibrate` gains `--heldout`, `--judge`, `--judge-floor`, `--judge-top`, `--judge-existing`, `--text`, `--embed-prefix`, and `--cache`, and reports latency p50 and p95, judge calls, and how often a duplicate's own task ranks among the 1, 3, and 5 closest.
  - A training set of 312 labeled pairs and a frozen held-out set of 164 pairs in `examples/intents/`.
  - Measured on the held-out set, on a laptop without a GPU: `embeddinggemma:300m` with the `qwen3:4b-instruct` judge at the default 5 s timeout reached `active_duplicate` precision 0.921 and recall 0.700, against 0.250 and 0.020 without the judge. That misses the M2.5 target of 0.95 and 0.80. A check took 5.5 s at the median and 10.4 s at p95. ADR-0006 has the tables.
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

- With an LLM configured, only the judge runs by default. The LLM extractor no longer runs unless `ZENTRI_LLM_STEPS` includes `extract`, so set `ZENTRI_LLM_STEPS=extract,judge` to keep the M2 behavior. Its effect on matching was not measured, and it adds a model call before the judge.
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
