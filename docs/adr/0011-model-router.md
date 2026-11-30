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
| Codex, OpenCode | The model flag each takes is checked against the versions in ADR-0009 when the kit is built, and recorded in this ADR's As built. | ADR-0009, Versions targeted |
| LLM endpoint | Unchanged from ADR-0006: an OpenAI-compatible chat endpoint the operator configures. | ADR-0006 |
