# 0011. The model router: cheap or frontier, decided by rules, applied by the kit

- Status: Accepted. M5 slice B builds it, off by default.
- Date: 2026-11-29
- Deciders: owner (approved M5 slice B on 2026-11-29)

## Context

A team that pays per token for its agents spends frontier prices on work a cheap model does as well, such as a typo, a version bump, or a docs fix. The product spec lists an optional router for that. Section 1.3 of the spec sets a hard limit. Zentri never uses a subscription's OAuth login for routing, and it never collects model credentials (T17). `server/internal/router` has been reserved for this since M0.

The forces are these.

1. **Zentri never sees model traffic.** The agent talks to its provider with the user's own credentials (ADR-0008). A router that proxied requests would hold those credentials and every prompt.
2. **The agent's command line picks the model.** Claude Code, Codex, and OpenCode each take a model flag when they start. The kit already builds that command line (ADR-0007).
3. **A wrong cheap pick costs more than it saves.** A cheap model that fails a hard task wastes a session. When unsure, the router picks the frontier model.
4. **Subscriptions are not API keys.** A subscription has its own model picker and limits. Routing applies only to sessions that declare an API key.
5. **The decision must be explainable and counted.** People need to see why a task got a model, and `zt stats` must show how often each tier ran.

## Decision

1. **Off by default, per project.** A lead turns it on with `PUT /v1/projects/{project_id}/router` (`router.update`, rule `lead`). `GET` is `router.read`, rule `viewer`. The config names a `cheap` and a `frontier` model for each agent kind (`claude`, `codex`, `opencode`), optional extra terms for the rules, and whether the optional model step runs. Model names must match `^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`.
2. **API-key sessions only.** `zt start` declares the session's credential kind as `api_key` or `subscription`. It defaults to `subscription` and changes only with `--credential api-key` or `ZENTRI_CREDENTIAL=api-key`. Zentri never reads a credential to find out. A subscription session gets no model, and the route records `skipped: subscription`.
3. **Rules first.** `router.Classify` is a pure function of the prompt and the rules. It returns a tier, the rule that fired, and the classifier. The first rule that matches wins.

   | Order | Rule | Tier |
   | --- | --- | --- |
   | 1 | A frontier term, such as `architecture`, `concurrency`, `migration`, `security`, `race`, `refactor`, `performance`, or `design` | frontier |
   | 2 | More than 60 words, or more than 3 file paths named | frontier |
   | 3 | A cheap term, such as `typo`, `rename`, `bump`, `docs`, `comment`, `lint`, `format`, or `changelog` | cheap |
   | 4 | 12 words or fewer | cheap |
   | 5 | Anything else | frontier |

   Terms match whole words, case-insensitively. A project's own terms are added to the defaults.
4. **The model step is optional and only breaks ties.** With `llm: true` and an LLM configured on the coordinator (ADR-0006), rule 5 asks the model for `cheap` or `frontier` under a 3-second timeout. Any failure, timeout, or other answer keeps `frontier`. The model sees the prompt, as intent extraction already does. It uses the coordinator's configured endpoint, never a user's credentials.
5. **Decided at registration, applied by the kit.** `POST /v1/projects/{project_id}/intents` takes an optional `route` object with `agent` and `credential`. When the intent starts a session, the coordinator classifies the prompt outside the transaction, stores the route with the session in it, and returns `route` with `tier`, `model`, `rule`, `classifier`, and `skipped`. `POST /v1/intents/{intent_id}/start` does the same for a queued intent, such as one asked for from Slack. The CLI adds the agent's own model flag when `model` is set, and the launcher passes the command line on unchanged. Nothing proxies model traffic.
6. **Counted.** Each route is a `session_routes` row (migration `00008`), with the session, the agent kind, the credential kind, the tier, the model, the rule, the classifier, and the time. `GET /v1/projects/{project_id}/stats` and `zt stats` add `routing` with counts per tier and of skipped routes in the window.

## Consequences

- A project that turns it on runs short, routine tasks on the cheap model and everything else on the frontier model, with no proxy and no new credential.
- The decision is visible. `zt start` prints the tier, the model, and the rule, and the row stays for stats and audits.
- The rules are keyword rules. They miss a hard task described in easy words, and the frontier default limits the cost of that.
- A user can declare `api-key` falsely. The only effect is a model flag on their own agent, which their subscription may refuse.
- A session created without an intent, through `POST /v1/projects/{project_id}/sessions`, is not routed.

## Alternatives considered

- **Proxy model calls through the coordinator and pick the model per request.** Rejected. It collects credentials and prompts (T17), and the spec forbids it for subscriptions.
- **Route in the CLI only.** Rejected. Every client would need the rules, and nothing would count the routes.
- **The model decides every route.** Rejected. It adds a model call to every start, and it is neither free nor explainable. Rules decide, and the model breaks ties when asked to.
- **Default to cheap when unsure.** Rejected, by force 3.

## Versions targeted

Checked on 2026-11-29.

| Component | Version or shape | Source |
| --- | --- | --- |
| Claude Code | 2.1.332. `--model <model>` picks the session's model. | `claude --help` |
| Codex | 0.172.0. `--model <MODEL>` (or `-m`) picks the session's model. It is a shared option flattened into the interactive command, so it goes before the prompt like `--model` for Claude Code. | `codex-rs/utils/cli/src/shared_options.rs` lines 21-23 and `codex-rs/tui/src/cli.rs` lines 66-67 and 106, at `rust-v0.172.0` (`3d86e43b`) |
| OpenCode | v2.4.2. The root command, the one the kit launches, takes no model flag. Only `opencode run` and `opencode mini` do. The config key `model` takes `provider/model`, and an `OPENCODE_CONFIG_CONTENT` document outranks the user's and the project's config. Only managed config under `/etc/opencode` outranks it. | `packages/cli/src/commands/commands.ts` lines 72-93, `packages/schema/src/config.ts` line 33, and `packages/core/src/config.ts` lines 300-315 and 382-390, at `v2.4.2` (`fc31a485`) |
| LLM endpoint | Unchanged from ADR-0006: an OpenAI-compatible chat endpoint the operator configures. | ADR-0006 |

## As built

Built on 2026-11-29 on branch `m5b/router`, from `c33f1a5` to `af9cbfd`, the commit that adds this entry. `scripts/e2e-m5b.sh` tests it from `main` since `dcff78e`. Nothing is pushed, so CI has not run it.

### What was built

- **Schema** (`028dcec`). Migration `00008_model_router.sql` adds `project_routers`, one row a project, and `session_routes`, one insert-only row a routed session. Their enums are mirrored in `server/internal/domain`. `zentri_app` gets `SELECT, INSERT, UPDATE` on `project_routers` and `SELECT, INSERT` on `session_routes`, and no `DELETE`.
- **The prose path detector moved** (`ad752ad`). Rule 2 counts the file paths a prompt names the way intent extraction does, so `intents.pathToken` moved unchanged to `paths.Token` in `pkg/paths`.
- **The rules and the decision** (`4fc3df9`). `router.Classify` is the table of Decision 3. `router.Config.Validate` checks the models and lowercases, sorts, and deduplicates at most 64 terms of one word each. `Service.SetConfig` writes the row and a `router.update` audit entry with the switches, the agents, and the terms, never the models. `Service.Decide` reads the config and decides. `router.Record` stores the route in the caller's transaction.
- **The tiebreak** (`60a4adc`). `modelclient.Tier` asks the coordinator's LLM for `cheap` or `frontier` under a strict schema, with the prompt in `<task>` tags, and errors on any other answer.
- **Routing at registration and at a queued start** (`0592c71`). The coordinator decides the route before the transaction, since the tiebreak may call the model, and records it in the transaction that creates the session. A queued start classifies the stored raw prompt. Project stats gain `routing`.
- **REST** (`cd082d3`). `GET` and `PUT /v1/projects/{project_id}/router`, through `router.read` (viewer) and `router.update` (lead), and the spec. The coordinator hands its LLM to the router whenever one is configured.
- **The kit** (`9a6064a`). `kit.ModelArgs` gives `--model MODEL` for Claude Code and Codex, next to `kit.PromptArgs`. `kit.OpenCodeModel` puts the model in the `OPENCODE_CONFIG_CONTENT` document. `kit.ValidModel` repeats the coordinator's model name check.
- **The CLI** (`4db3e03`). `zt start --credential api-key|subscription`, `ZENTRI_CREDENTIAL`, the `model` line, `zt router show [--json]`, `zt router set --file FILE`, and the routing line in `zt stats`.
- **Docs** (the commit that adds this entry). The threat model (T17, T21, and the new T47), the changelog, the README, the schema doc, and `deploy/.env.example`.

The request and the answer, as built:

```json
{"route": {"agent": "claude", "auth": "api_key"}}

{"route": {"agent": "claude", "auth": "api_key", "tier": "cheap",
           "model": "claude-haiku-4-5", "rule": "cheap_term", "classifier": "rules"}}
```

### Deviations

1. **The field is `auth`, not `credential`.** `TestSpecHasNoCredentialFields` refuses an API field named like a credential (T17), and `auth` with the values `api_key` and `subscription` says the same thing. The CLI flag stays `--credential`.
2. **OpenCode gets its model through its config.** Its root command has no model flag (Versions targeted). On the host the kit merges `model` into the `OPENCODE_CONFIG_CONTENT` document it already writes. In a sandbox the launcher passes `{"model": MODEL}` as that variable, and the managed kit under `/etc/opencode` supplies the rest.
3. **Four skip reasons, not one.** `disabled` means the project's router is off. That route is returned, so `zt start` can say so, but not recorded, so stats count only what a project's router decided. `no_model` means the config names no models for the agent. `no_prompt` means a queued start found no raw prompt it could read. `subscription` is Decision 2's. A `subscription` or `no_model` route still records the tier and the rule the prompt got.
4. **The model breaks a tie only when its answer can change a model.** Decision 4 asks it on any rule 5 prompt with `llm: true`. As built it is asked only when the route will also apply a model, an `api_key` session of an agent with models, so a prompt leaves for the model no more often than it must.
5. **A model on the command line wins.** `zt start` asks for no route when the agent command already has `--model`, `-m`, or `--model=`, so it never passes two model flags.
6. **`zt start` prints the model line whenever a route comes back**, the router off included, so a person who declared `api-key` sees why the agent keeps its own model.
7. **The CLI checks the model name again.** A routed name that fails the check is not passed. `zt start` warns on stderr and launches the agent on its own model.

### Known limits

- A session created through `POST /v1/projects/{project_id}/sessions` is not routed, as Consequences says.
- The route is decided before the registration knows its class, so with `llm: true` a prompt can reach the model for a registration that ends up asking the person to resolve a duplicate.
- A lead's change made between the decision and the transaction applies from the next start.
- An agent-level `model` in OpenCode's config, or a `model` in managed config under `/etc/opencode`, outranks the routed one.
- OpenCode names its models `provider/model`. The coordinator checks only the name's characters, so a lead can set a name OpenCode refuses.
- The tiebreak uses the LLM at `ZENTRI_LLM_BASE_URL` whatever `ZENTRI_LLM_STEPS` says. A project reaches it only with `llm: true`.
- The default terms are English words. A prompt in another language falls to the word counts and rule 5, unless the project adds its own terms.

### Verified

Run locally on macOS with Docker Desktop on 2026-11-29, before CI.

- `make build test lint` passed, and `make test-integration` passed against pgvector/pgvector:pg16 in 3 min 26 s. One earlier integration run failed `TestPreCommitClaimsTheStagedFilesAndWarnsAboutHeldOnes` in `cli/internal/hook`, which this slice does not change, while another worktree's gates ran on the same machine. Its 400 ms pre-commit deadline passed ten runs out of ten alone.
- `scripts/e2e-m5.sh` passed in 16 s after `make build`.
- A throwaway script outside the repository ran the real `zt` against the coordinator image in Compose, with a fake tmux and a fake `claude`. The router showed off. An engineer's `zt router set` got the lead-only message. A lead set it. An `api-key` typo task launched `claude` with `--model claude-haiku-4-5`, a billing task with `--model claude-opus-4-1`, and a subscription task with no `--model`. `zt stats` said 1 cheap, 1 frontier, 1 on the agent's own model, and `session_routes` held the three rows.
- After the merge to `main`, `scripts/e2e-m5b.sh` (in `make e2e`) runs the same scenario in the repository. An engineer's `zt router set` is refused. With the router on, an `api-key` typo fix launches the fake `claude` with `--model claude-haiku-4-5` (cheap, by `cheap_term`), a redesign with `--model claude-opus-4-1` (frontier, by `frontier_term`), and a subscription task with no `--model`. `session_routes` holds the three rows, and `zt stats --json` gives `routing` as 1 cheap, 1 frontier, and 1 skipped. It passed five runs in a row on macOS against Docker Desktop on 2026-11-29.

### Not yet verified

- No real agent has started on a routed model. The Codex flag and the OpenCode config key were read in each project's source at the tags above, not run.
- The tiebreak ran against a fake model only.
- The sandbox path is tested in Go only. `make e2e-openshell` has not run with a routed model.
- CI has not run the slice. It is local until the owner pushes.

## Amended 2026-11-30

The slice is on `main`, and CI runs it there. The `ci` workflow runs the Go tests, and the `e2e` workflow runs `scripts/e2e-m5b.sh`. Both passed on `main` at `758e347` on 2026-11-30. The router still runs against fake models only.
