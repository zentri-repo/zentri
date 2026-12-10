# 0010. The Slack bot: identity links, acting as a linked user, and a delivery outbox

- Status: Accepted. M5 slice B built it against a fake Slack ([As built](#as-built)). On 2026-12-09 a real workspace ran the bot once, in Socket Mode, with the manifest installed: `/zentri link` refused an expired code and accepted a fresh one, and the message shortcut added a document as the linked engineer.
- Date: 2026-11-29
- Deciders: owner (approved M5 slice B on 2026-11-29)

## Context

Slice A (ADR-0009) lets people answer questions and approve decisions from the CLI. Product managers and other people who never open a terminal need the same from Slack. They also need to ask for work there and see at once when someone already started it. ADR-0001 puts the bot in `integrations/slack-bot`, in TypeScript on Slack Bolt, Node 22 and pnpm. ADR-0003 gives the bot an integration token with the scope `slack:act-as-verified-user` and says the bot verifies Slack's `v0` signatures. ADR-0009 section 7 left the Slack channel and an outbox to this slice.

The forces are these.

1. **A Slack display name proves nothing.** Anyone can rename themselves "Lead". Only the user and team IDs in a request that Slack signed identify a person, and only a link that both sides proved ties them to a Zentri user (T10).
2. **The bot must never decide authorization.** It is a translator. Every check runs in the coordinator's single `authorize()` table, against the linked user's current role (ADR-0003).
3. **A signed request can be replayed.** Slack signs a timestamp and the body. Bolt rejects a timestamp more than 5 minutes old, and it keeps no record of requests it saw, so it accepts the same request twice inside that window (T9).
4. **Slack is down sometimes, and it rate-limits.** `chat.postMessage` answers HTTP 429 with `Retry-After`. A notice that fails once must still arrive. ADR-0009's `Notifier.Send` runs after the commit, best effort, and a crash between the two loses the message.
5. **Agent text is hostile.** A question's text comes from an agent that a repository may have steered (T43). In Slack, `<!channel>` pings everyone and `<url|label>` disguises a link.
6. **Least privilege on both sides.** The coordinator holds no Slack credential today, and it makes no call to Slack. The bot holds a bot token, a signing secret, and one Zentri integration token. Neither side needs more.
7. **The owner has no Slack app yet.** Everything must run against a fake Slack, and the real adapter must be ready for the owner's workspace.

## Decision

### 1. Shape

1. The bot is a stateless translator between Slack and the coordinator's REST API. It keeps two small caches in memory, both safe to lose. One holds the request signatures it saw in the last 5 minutes. The other holds pending work requests for 15 minutes (section 4).
2. The coordinator owns identity links, authorization, and a durable delivery outbox. The bot pulls deliveries from the outbox and posts them to Slack. The coordinator never calls Slack and holds no Slack credential.
3. Slack sits behind a `SlackApi` interface in the bot (`postMessage`, `updateMessage`, `openView`, `respond`). The real adapter wraps `@slack/web-api`. Tests use a fake that records calls and can fail on demand.

### 2. Identity links

1. A link ties one Slack user (`team_id`, `user_id`) to one Zentri user in one org. Each side is unique. Linking a Zentri user again replaces its old link, and the replacement is audited.
2. **A link code proves the Zentri side.** A user mints one with `zt slack link` (`POST /v1/me/slack-link-code`). An admin can mint one for a user who has no CLI with `zt slack link --user <handle>` (`POST /v1/users/{user_id}/slack-link-code`) and hand it over privately, as with an invite. A code is single use, expires after 10 minutes, carries 60 bits of randomness, and is stored as a SHA-256 hash. It is shown once.
3. **A signed Slack request proves the Slack side.** The user types `/zentri link <code>` in Slack. The bot verifies the request and sends the code with the Slack-verified `team_id` and `user_id`. A bad, expired, or used code gets one generic error, so a caller cannot tell them apart.
4. `/zentri unlink` in Slack, `zt slack unlink` for oneself, and `zt slack unlink --user <handle>` for an admin remove a link. `zt slack status` shows one's own link.
5. This amends ADR-0003, which had an admin link Slack IDs by hand. A typed Slack ID can name the wrong person. A code that the person carries from one side to the other cannot.

### 3. Acting as a linked user

1. The bot calls the coordinator's existing routes with its integration token and the header `Zentri-Slack-User: <team_id>:<user_id>`, taken only from a verified Slack request.
2. Authentication accepts the header only from an integration token with the scope `slack:act-as-verified-user`. It looks up the link and builds a principal for the linked user, with that user's role now, marked as delegated through Slack. A header on any other token is refused with 401.
3. An unlinked Slack user is refused with 403 `slack_user_not_linked` on every route. ADR-0003's optional requester rights for unlinked users are not built.
4. `authorize()` lets a delegated principal take only these actions, and each still passes its own rule as the user: `me.read`, `projects.list`, `projects.read`, `intents.check`, `intents.create`, `intents.read`, `questions.read`, `questions.answer`, `decisions.read`, and `decisions.review`, plus `slack.unlink` for itself. ADR-0019 adds `intents.dispatch`, for the Dispatch button. ADR-0024 adds `context.add`, for the message shortcut that adds a message to the knowledge base. Everything else is denied: tokens, users, invites, integration tokens, project and threshold changes, sessions, claims, the merge check, and MCP.
5. A delegated registration never starts an agent. It stores the intent as `queued` (or merged, watching, or escalated, by its resolution) and never mints a session token, whatever the user's role. An engineer starts it later with `zt start --intent`.
6. The audit chain records the linked user as the actor, as if they had used the CLI.

### 4. Asking for work

1. `/zentri request <project> <text>` checks the intent as the linked user (`POST /v1/projects/{project_id}/intents/check`). The project is a slug, which the bot resolves with `GET /v1/projects`.
2. A `new` intent is registered at once, and the bot answers with its ID and status.
3. Any match shows the classification, up to three candidates with their status, and one button for each choice the coordinator allows. The default choice is the primary button. The bot keeps the text for 15 minutes under a random key bound to the Slack user, because a button's value holds at most 2,000 characters. A click from another Slack user, or after the key expired, is refused. The click registers with that resolution.

### 5. Questions and decisions from Slack

1. A `question_asked` or `question_escalated` delivery becomes a direct message with an **Answer** button. **Answer** opens a modal with a text field. Submitting answers as the linked user (`POST /v1/questions/{question_id}/answer`).
2. A `decision_pending` delivery becomes a direct message with **Approve** and **Reject** buttons. A click reviews as the linked user (`POST /v1/decisions/{decision_id}/review`). The coordinator applies `decisions.review` (a lead, not the proposer). A refusal shows the user an ephemeral message, and nothing changes.
3. After an answer or a review the bot replaces the buttons with the outcome through the interaction's `response_url`.
4. Agent text renders as `plain_text`, never `mrkdwn`. Anything the bot must put in `mrkdwn` escapes `&`, `<`, and `>` first, which disarms mentions and links. Text is cut to Slack's limits (3,000 characters per section).

### 6. The delivery outbox

1. `Batch.Commit` writes, in the same transaction as each user notice, one `slack_deliveries` row for every recipient who has a Slack link. A message exists in the outbox exactly when its notice exists. Session notices go to agents, so they get no row.
2. The bot leases due rows (`POST /v1/integrations/slack/deliveries/lease`). Each lease sets `leased_until` and a fresh lease ID, and adds one attempt, under `FOR UPDATE SKIP LOCKED`. A row whose lease ran out is due again, so a bot that crashed mid-delivery loses nothing.
3. The bot acknowledges each row with its lease ID (`POST /v1/integrations/slack/deliveries/{delivery_id}/ack`) and an outcome. `delivered` closes it. `retry` sets the next attempt at the larger of Slack's `Retry-After` and `base × 2^(attempts−1)`, capped at 15 minutes. `failed` is for permanent errors and closes the row as `dead`. A row that reaches 8 attempts is `dead` too. An ack with a lease ID that is no longer current is refused with 409, so a slow bot cannot close a row someone else holds. A repeated ack of a closed row changes nothing.
4. Delivery is at least once. A bot that posts and then crashes before its ack posts the message again. That is better than losing a request for approval.
5. `base` is 10 seconds, and `ZENTRI_SLACK_RETRY_BASE` changes it. The outbox has no `DELETE` grant. Pruning old rows waits for a retention job.
6. The existing `Channel` interface stays for best-effort, in-process channels and for tests. Slack does not use it, because `Notifier.Send` runs after the commit and cannot promise delivery. This is a deliberate change from ADR-0009 section 7.2, which expected the Slack channel to be a `Channel`.

### 7. Verifying Slack requests

1. In HTTP mode the bot verifies every request itself before Bolt sees it. It computes HMAC-SHA256 with the signing secret over `v0:<X-Slack-Request-Timestamp>:<raw body>` and compares it with `X-Slack-Signature` in constant time. It rejects a timestamp more than 5 minutes from now in either direction, and it rejects a signature it already accepted inside that window. All three answer 401 with no detail.
2. The bot checks that `team_id` (or `team.id`) equals `SLACK_TEAM_ID` before it calls the coordinator.
3. In Socket Mode, Slack delivers requests over a WebSocket that the bot opened with its app-level token, so there is no signature to check. The team check still applies.

### 8. Secrets and the service credential

1. The bot reads `SLACK_BOT_TOKEN`, `SLACK_SIGNING_SECRET` (HTTP mode), `SLACK_APP_TOKEN` (Socket Mode), and `ZENTRI_TOKEN` from the environment, or from a `_FILE` variable naming a file. It never logs them, never puts them in an error, and never sends one anywhere but its own service.
2. `ZENTRI_TOKEN` is an integration token with the single scope `slack:act-as-verified-user`. An admin issues it with `POST /v1/integration-tokens`. Alone, without the header, it can only lease and acknowledge deliveries and redeem link codes.
3. The bot's logs carry request IDs, action names, outcomes, and error types. They carry no message text and no token.

### 9. Transport

The bot runs in Socket Mode by default, so the owner needs no public URL. HTTP mode needs a public HTTPS URL that reaches the bot, and it is the mode the end-to-end test drives, because the fake Slack sends signed requests. `integrations/slack-bot/manifest.yaml` is the app manifest for Socket Mode, and its comments name the three lines HTTP mode changes. Bot scopes are `commands` and `chat:write`. `views.open` needs no scope. Nothing reads Slack profiles, so the bot does not ask for `users:read`.

*Note, 2026-11-30.* HTTP mode is now the default, and Socket Mode is opt-in with `SLACK_MODE=socket`, because Socket Mode has not run against real Slack. `manifest.yaml` is now the HTTP manifest, and its comments name the three lines Socket Mode changes. The M6 slice C follow-ups under As built record it.

### 10. Routes

| Action | Rule | Route |
| --- | --- | --- |
| `slack.link_code.create` | a human, for themself | `POST /v1/me/slack-link-code` |
| `slack.link_code.create_for` | `admin` | `POST /v1/users/{user_id}/slack-link-code` |
| `slack.link.read` | a human, for themself | `GET /v1/me/slack-link` |
| `slack.unlink` | a human or a delegated principal, for themself; or `admin` | `DELETE /v1/me/slack-link`, `DELETE /v1/users/{user_id}/slack-link` |
| `slack.link.create` | integration, `slack:act-as-verified-user`, with the header | `POST /v1/integrations/slack/links` |
| `slack.deliveries.lease` | integration, `slack:act-as-verified-user` | `POST /v1/integrations/slack/deliveries/lease` |
| `slack.deliveries.ack` | integration, `slack:act-as-verified-user` | `POST /v1/integrations/slack/deliveries/{delivery_id}/ack` |

### 11. Wire shapes

The bot and the coordinator agree on these bodies. `openapi.yaml` is the reference.

```text
POST /v1/integrations/slack/links            header Zentri-Slack-User: T…:U…
  → {"code": "ZL-…"}
  ← 201 {"user": {"id", "handle", "role"}, "replaced": bool}
  ← 401 invalid_link_code

POST /v1/integrations/slack/deliveries/lease
  → {"max": 1..50, "lease_seconds": 10..300}
  ← 200 {"deliveries": [{"id", "lease_id", "attempt", "team_id", "slack_user_id",
                         "kind", "text", "payload", "created_at"}]}

POST /v1/integrations/slack/deliveries/{delivery_id}/ack
  → {"lease_id", "outcome": "delivered" | "retry" | "failed",
     "error_type"?: string, "retry_after_seconds"?: int}
  ← 200 {"status": "delivered" | "pending" | "dead", "next_attempt_at"?: time}
  ← 409 lease_lost

Any delegated call that names an unlinked Slack user
  ← 403 {"code": "slack_user_not_linked"}
```

`payload` is the notice payload of ADR-0009 section 7.3, so it holds raw agent text. `error_type` is one of a fixed set (`slack_rate_limited`, `slack_unavailable`, `slack_rejected`, `timeout`). Link codes are `ZL-` and three groups of four Crockford base32 characters.

### 12. Tables

Migration `00010` adds `slack_links`, `slack_link_codes`, and `slack_deliveries`. The app role gets `SELECT`, `INSERT`, and `UPDATE` on them, and `DELETE` on `slack_links` only, since unlinking removes the row. The audit chain records every link, replacement, and unlink.

## As built

This entry covers the coordinator side, built on 2026-11-29 on the branch `m5b/slack-server` from `c33f1a5`, then rebased onto `af9cbfd` after the bot and the model router merged, up to the commit that adds it. The hashes below are the rebased ones. The bot in `integrations/slack-bot` was built on its own branch, from `531db39` to `ef2bade`, and its README records how to run it. The end-to-end run that joins the two, `scripts/e2e-m5b.sh`, came after both merged (`dcff78e`, `2046023`, and the commit that adds its results here). Nothing is pushed, so CI has not run it.

### What the coordinator side built

- **Tables** (`cc99b9d`). Migration `00010_slack.sql` (numbered `00007` until the router and the skill level grant took `00008` and `00009` first), and the delivery enums in `server/internal/domain`.
- **Links and the outbox** (`0e9a4e0`, `2be8974`, `2087be7`). `server/internal/slack` mints, redeems, and removes links, resolves a Slack user to a Zentri user, and leases and acknowledges deliveries.
- **Notify** (`ec706c0`). `Batch.Commit` writes a delivery row for each user notice whose recipient has a link, in the notice's own transaction.
- **Authorization** (`f4c1eff`). The actions of section 10, the scope `slack:act-as-verified-user`, and the allowlist of section 3.4. A delegated registration is stored as `queued` and mints no session token.
- **REST** (`53810d7`). The routes of section 10, the `Zentri-Slack-User` header, and their entries in `openapi.yaml`.
- **The server** (`ec23e8f`). `zentri-server serve` mounts the Slack service and reads `ZENTRI_SLACK_RETRY_BASE`.
- **The CLI** (`a259b1f`). `zt slack link [--user <handle>]`, `zt slack unlink [--user <handle>]`, and `zt slack status`.
- **Docs** (the commit that adds this entry). This entry, the threat model (T10 and the new T48 to T50), the schema doc, and the changelog.

### Deviations

1. **Two unlink actions.** Section 10 gives `slack.unlink` both routes. As built, `slack.unlink` is `DELETE /v1/me/slack-link` for oneself, and the new `slack.unlink_for` is `DELETE /v1/users/{user_id}/slack-link` for an `admin`, because every action has exactly one route (`TestEveryActionHasOneRoute`). Only `slack.unlink` is in the allowlist.
2. **The unlinked error uses the standard envelope.** Section 11 shows `403 {"code": "slack_user_not_linked"}`. As built it is `403 {"error": {"code": "slack_user_not_linked", "message": "…"}}`, like every other error, so the bot reads `error.code`.
3. **The grants are narrower than section 12.** `slack_links` gets `SELECT`, `INSERT`, and `DELETE` and no `UPDATE`, since a link is replaced by a delete and an insert. `slack_link_codes` may update only `used_at`, and `slack_deliveries` only the columns a lease and an ack write. Without `UPDATE` the coordinator cannot take `FOR UPDATE` on a link, so two redemptions that race for one Slack user meet at the unique key instead (`2be8974`).
4. **Ending a link ends its pending deliveries.** Section 6 does not say so. An unlink, or a link that replaces another, marks the user's pending rows `dead`, so no new message goes to a Slack user who is no longer linked. The audit entry records how many in `dropped_deliveries`. `zentri_slack_deliveries_total` does not count them.
5. **A Slack user linked to another Zentri user gets 409 `slack_user_linked`** on `POST /v1/integrations/slack/links`, and the code stays unused. Section 11 names no answer for it. A code redeemed for the link its user already has is spent, and nothing else changes or is audited.
6. **The header's edges.** A malformed header, or more than one, is 400. The header on any token but the bot's is 401 `unauthenticated`. `POST /v1/integrations/slack/links` needs the header (400 without it) and acts as the bot, not as a linked user. A server built with no Slack service refuses the header.
7. **What a delegated principal holds.** It carries the scope of a user token for the user's role, marked as via Slack. `GET /v1/me` adds `"via": "slack"`. `/mcp` refuses it with 403. Request logs add `via=slack` and the integration token's ID.
8. **An ack of a delivery in another org is 404.** The coordinator reads the delivery's org before it authorizes, as for other org-owned rows.
9. **Queued work starts with `zt start --queued`, and not every engineer may start it.** Section 3.5 names `zt start --intent`, which does not exist. The flag that starts a queued intent is `zt start --queued <intent> [prompt]`, from M2. Its action, `intents.start`, lets a `lead` start any queued intent and an `engineer` only one they own, so work a requester asks for from Slack waits for a lead. The session belongs to the person who starts it. `scripts/e2e-m5b.sh` shows an engineer refused with 403 and a lead starting it.

### Known limits

Updated 2026-11-30. The M6 slice C follow-ups below closed three of the limits first listed here. Intent notices now reach Slack, the outbox is pruned after 30 days, and each Slack user has a rate limit of their own.

- A row the bot leased before its user unlinked may still post once.
- A delivery is deleted 30 days after it was queued, delivered or not. A bot that is down that long loses the Slack copy of what was queued before then. The in-app notice stays.
- Each Slack user's rate limit is keyed by the Slack user the bot names. A bot host in an attacker's hands can name a new one for each call, so there the bot token's limit, 10 a second with bursts of 30, is the only cap on link-code guesses.
- The prune is not audited. `zentri_slack_deliveries_pruned_total` and a log line record it.
- Two codes for one Zentri user, redeemed in the same instant from two Slack users, can answer the loser 409 `slack_user_linked` although that Slack user is free. A new code links it.

### Verified

On 2026-11-29, on macOS against Docker Desktop, before the rebase, at `308d6ce` with this entry's docs:

- `make build test lint` passed, with golangci-lint at 0 issues, the license header check, and shellcheck.
- `make test-integration` passed against a fresh Postgres 16 with pgvector, including the 13 Slack integration tests named under T10, T48, T49, and T50 in the threat model. In the first run one test outside this work failed, `TestPreCommitClaimsTheStagedFilesAndWarnsAboutHeldOnes` in `cli/internal/hook`, which this branch does not change. It passed five runs on its own, and a second full run of `make test-integration` passed.
- `scripts/e2e-m5.sh` passed after `make build`, in 15 seconds.

On 2026-11-29, on macOS against Docker Desktop, on `main` after both branches merged, `scripts/e2e-m5b.sh` passed five runs in a row, in 17 s each where timed. The first run failed only because the script did not expect the bot to log its refusal of an unsigned probe. It runs the built bot in HTTP mode between the fake Slack in `integrations/slack-bot/src/fake` and the coordinator image in Compose, with the real `zt`, a fake `tmux`, and a fake `claude`. It shows:

- `/zentri link` with a forged signature and with a timestamp 400 s old each get a bare 401 and reach nobody, and the code they carried still links its owner. A used code links nobody.
- A requester asks from Slack for the work an engineer is doing. She is told it duplicates work in progress and offered watch or escalate, and nothing is registered until she picks watch. She then asks for new work, and it is stored `queued` with no session. A Slack user with no link is refused.
- An engineer's `zt start --queued` of that intent gets 403. A lead starts it, and her agent gets the requester's task.
- An agent's question reaches its engineer through the outbox. He answers in the modal, and the agent reads the answer over MCP. An unlinked user and a requester are refused.
- The fake Slack fails the next post with a 503. The bot reports a retry, and the row is delivered on attempt 2, at least 1 s later with `ZENTRI_SLACK_RETRY_BASE=1s`.
- An unlinked user, an engineer, and a requester cannot approve or reject a high-risk decision. A lead approves it, a replay of her click gets 401, and a second review is refused. The audit entries are `decision.propose by session, decision.review by user`, and the server's request log shows `via: slack` and the bot token's ID on the review.
- After `zt slack unlink` the bot no longer acts for that person.
- No bot token, signing secret, integration token, admin or user token, or link code is in the bot's log or the server's log, and no link code is in the CLI's output beyond `zt slack link`.

### Not yet verified

- No real Slack workspace and no running bot has called these routes. The Go integration tests call them over HTTP with a generated integration token.
- Socket Mode, the default transport, has not run. Its client opens a WebSocket to Slack, which the fake does not serve, so `scripts/e2e-m5b.sh` runs the bot in HTTP mode.
- The Slack app manifest in `integrations/slack-bot/manifest.yaml` has not been installed in a workspace.
- CI has not run the branch.

### M6 slice C follow-ups as built (2026-11-30)

The owner approved four M5 follow-ups on 2026-11-30, recorded in `docs/plan/ROADMAP.md` under M6. They were built on the branch `m6c-slack-followups` from `a8600d5`. Nothing is pushed, so CI has not run them.

- **HTTP mode by default** (`6542af8`). `SLACK_MODE` defaults to `http`. Socket Mode needs `SLACK_MODE=socket` and the app-level token. `manifest.yaml` is the HTTP manifest, with `https://bot.example.com/slack/events` as a placeholder request URL. `scripts/e2e-m5b.sh` sets no mode and checks that the bot's `started` log line says `"mode":"http"`.
- **Retention** (`db3cfbb`). Migration `00012_slack_delivery_retention.sql` adds the `NOLOGIN` role `zentri_retention`, which alone holds `DELETE` on `slack_deliveries`, and `prune_slack_deliveries()`, a `SECURITY DEFINER` function it owns, with `search_path` pinned. The function deletes every delivery created more than 30 days before the database's `now()` and returns the count. `zentri_app` may only execute it and still holds no `DELETE` on the table. `zentri-server serve` calls it on each `--sweep-interval`, 1 minute by default, adds the count to `zentri_slack_deliveries_pruned_total`, and logs `slack: prune deliveries` when it deleted any.
- **Every user notice reaches the outbox** (`06a3c8c`). `notices.InsertUser`, the one writer of a user notice, now writes the notice's delivery in its own transaction, and `notify.Batch.Commit` no longer does. Watcher, escalation, and unblocked notices now reach a linked recipient, as section 6.1 says. The bot renders each kind with a fixed mrkdwn heading and puts the notice text, the intent's summary, and intent IDs in `plain_text` (section 5.4). An unblocked notice names the `zt start --queued` command that starts the work.
- **A rate limit for each Slack user** (`aeadbd9`). `delegate()` spends a bucket keyed by the verified `<team_id>:<user_id>`, after the bot token's own, at 1 a second with bursts of 10 (`ratelimit.SlackUser`). Every delegated call and `slack.link.create` spend it. A refusal is the usual 429 `rate_limited` with `Retry-After`, counted as `zentri_rate_limited_total{limiter="slack_user"}`. The bot reads `Retry-After` and tells the person "Too many requests. Try again in N s.", in a private reply or in the answer modal.
- **The end-to-end run** (`6e998f8`). `scripts/e2e-m5b.sh` now shows a watcher notice reach its engineer in Slack, and the first sweep delete a delivery queued 31 days ago and keep one queued 29 days ago.

#### Deviations

1. **The prune takes no cutoff.** It reads the database clock, so no caller can widen it, and tests backdate `created_at` instead of moving the fake clock.
2. **Pruned rows have their own counter.** `zentri_slack_deliveries_total` counts the bot's acks by outcome, and a pruned row is not one, so `zentri_slack_deliveries_pruned_total` counts them.
3. **The prune deletes every status.** A pending row 30 days old is deleted unsent. The second known limit above says what that costs.
4. **The prune is not audited.** A delivery is a copy of a notice the coordinator keeps, as `docs/architecture/schema.md` says.
5. **A delivery's text is the notice's digest line**, and its payload is the notice's payload. `notices.InsertUser` stores a missing payload as `{}`, since a delivery's payload must be an object, and `slack.EnqueueUser` now takes the payload as raw JSON. `slack.NewService` takes a logger for the prune loop.
6. **An unblocked notice shows the intent's summary** in place of the notice text when its payload carries one.
7. **The bot's 429 is its own error kind.** It was `unavailable` with reason `rate_limited`. It is now `rate_limited` with the seconds to wait. A missing or non-numeric `Retry-After` reads as 1 s, and the bot shows at most an hour.
8. **One older test advances its clock.** `TestDelegatedPrincipalTakesOnlyTheAllowlist` sends 14 calls as one Slack user, so it moves the fake clock a second between them.
9. **The end-to-end run waits for the sweep.** `--sweep-interval` is a flag the Compose file does not set, so scenario 7 waits for the first sweep a minute after the coordinator starts, and the run takes about 50 s longer.
10. **The end-to-end run passes the pending-request key as `--value=<key>`.** The key is base64url, and about one run in 64 it starts with a dash, which the fake sender's `parseArgs` reads as an option. One run during this work failed that way.

#### Verified

- On `6e998f8`, with `DOCKER_CONTEXT=desktop-linux`, each target passed. `make build` took 8 s, `make test` 210 s, `make lint` 14 s, and `make test-integration` 212 s, 444 s in all. `scripts/e2e-m5b.sh` passed in 69 s.
- The bot's Vitest suite passed its 54 tests, and its lint, which runs ESLint, `tsc --noEmit`, and Prettier, is clean.
- `TestPruneDeletesDeliveriesOlderThan30Days` backdates a pending row 31 days, a dead one 45 days, and a pending one 29 days, and the prune deletes the first two, keeps the third, and deletes nothing when run again. Moving the cutoff to 28 days fails it. `TestPruneRoleIsScoped` shows `zentri_app` gets permission denied on `DELETE` and is not a member of `zentri_retention`, `PUBLIC` cannot execute the function, and `zentri_retention` cannot log in and holds nothing the prune does not need. A second migration leaves one `zentri_retention`.
- `TestIntentNoticesReachTheOutbox` shows the watcher, escalation, and unblocked notices each write one delivery for a linked recipient and none for an unlinked one, and an escalation that fails at commit leaves neither a notice nor a delivery. Taking the outbox write out of `notices.InsertUser` fails it and `TestOutboxEnqueuedInSameTransaction`.
- `TestSlackUserRateLimit` shows one Slack user spend their burst and get a 429 with `Retry-After`, while another Slack user through the same bot is still served, link-code guesses spend the same bucket, and a second later the bucket has refilled. Keying the bucket on the user ID alone, without the team, fails it.
- The bot's tests show a 429 with `Retry-After: 7` reach the person as "Too many requests. Try again in 7 s.", and a missing, dated, or huge header read as 1 s, 1 s, and 3600 s. Hard-coding the wait to 1 s fails two of them.
- `scripts/e2e-m5b.sh` starts the bot with no `SLACK_MODE` and sees it run in HTTP mode. It shows a watcher notice reach its engineer in Slack. Scenario 7 shows the first sweep, run by the coordinator as `zentri_app`, delete a delivery queued 31 days ago and keep one queued 29 days ago, with `zentri_slack_deliveries_pruned_total 1` and a `slack: prune deliveries` log line that has `"pruned":1` and no error.

#### Not yet verified

- Socket Mode, now opt-in, ran against a real workspace on 2026-12-09 for linking and the message shortcut only. HTTP mode has not run against real Slack.
- A migration role that is not a superuser. Migration `00012` gives the function to `zentri_retention`, which needs a superuser or a member of that role. The Compose database owner is a superuser.
- CI has not run the branch.

## Consequences

- A product manager can link once, ask for work, answer questions, and approve or reject decisions in Slack. Every one of those passes the same `authorize()` row as the CLI.
- The coordinator still holds no Slack credential and makes no call out, so T12's webhook risk does not grow. The bot needs no inbound path from the coordinator.
- A bot compromise lets an attacker act as any linked user, within the allowlist in section 3, until an admin revokes the integration token. The allowlist keeps token minting, user changes, and session control out of reach.
- A notice now has two records, the in-app notice and the delivery row. Both are written in one transaction.
- Slack users may see a message twice after a bot crash.
- The pending work requests live in one bot process. A restart drops them, and the user asks again. Running two bot replicas needs a shared cache first.

## Alternatives considered

- **The coordinator posts to Slack through a `Channel`.** Rejected. It puts a bot token in the coordinator, adds outbound calls from it, and splits Block Kit between Go and TypeScript, so the action IDs that buttons send would be defined in two languages.
- **The coordinator pushes deliveries to the bot over a signed internal webhook.** Rejected. It needs a second shared secret, an inbound endpoint on the bot, and a retry loop in Go that the outbox already gives.
- **A Slack user token per person, or OAuth "Sign in with Slack".** Rejected for now. It needs a distributed app, user scopes, and token storage, which the link code avoids.
- **Admins type Slack IDs to link users (ADR-0003 as written).** Replaced. A typo links the wrong person, and nothing proves the person agreed.
- **Trust Bolt's own verification alone.** Rejected. Bolt keeps no replay record, so the bot adds one.
- **Requester rights for unlinked Slack users.** Deferred. Nobody asked for it, and it lets anyone in the workspace create intents.

## Versions targeted

Checked on 2026-11-29.

| Component | Version or shape | Source |
| --- | --- | --- |
| `@slack/bolt` | 5.1.0 (2026-09-02). CommonJS with types. Node `>=20`. `App` options `token`, `signingSecret`, `socketMode`, `appToken`, `receiver`, `signatureVerification` (default true), `clientOptions.slackApiUrl`. With `token`, `botId`, and `botUserId` set it skips `auth.test`. Rejects timestamps over 5 minutes old, accepts future ones, and keeps no replay record. Exports `verifySlackRequest` and `isValidSlackRequest`. | `npm view @slack/bolt`; `dist/App.js`, `dist/receivers/verify-request.js`, `dist/index.d.ts` |
| `@slack/web-api` | 8.5.0. Default `slackApiUrl` `https://slack.com/api/`. Retries 10 times over about 30 minutes by default, and waits out 429s unless `rejectRateLimitedCalls` is set. The bot sets `rejectRateLimitedCalls: true` and no retries, because the outbox owns retries. | `dist/WebClient.js` lines 122 to 448 |
| `@slack/socket-mode` | 3.2.0. Needs an `xapp-` token with `connections:write`. | <https://docs.slack.dev/apis/events-api/using-socket-mode> |
| Request signing | `v0:{timestamp}:{raw body}`, HMAC-SHA256 hex, header `X-Slack-Signature: v0=<hex>`, `X-Slack-Request-Timestamp`. The docs' example rejects requests over 5 minutes old. | <https://docs.slack.dev/authentication/verifying-requests-from-slack> |
| Slash commands | Form-encoded `team_id`, `user_id`, `command`, `text`, `response_url`, `trigger_id`, `api_app_id`. Ack within 3,000 ms. `response_url` works up to 5 times in 30 minutes. | <https://docs.slack.dev/interactivity/implementing-slash-commands> |
| Interactivity | `block_actions` carries `user.id`, `team.id`, `actions[].action_id`, `actions[].value`, `response_url`, `trigger_id`. A `trigger_id` lasts 3 seconds and works once. Button text at most 75 characters, value 2,000, `action_id` 255. Section text 3,000. 50 blocks per message, 100 per modal. | <https://docs.slack.dev/reference/interaction-payloads/block_actions-payload>, <https://docs.slack.dev/reference/block-kit/block-elements/button-element> |
| Text escaping | Escape `&`, `<`, `>` in `mrkdwn`. `plain_text` does not format. Whether `plain_text` renders `<@U…>` is not documented, so agent text is escaped before it is cut and placed. | <https://docs.slack.dev/messaging/formatting-message-text> |
| `chat.postMessage` | Scope `chat:write`. A user ID as `channel` posts to the app's DM with that user. About one message per second per channel. HTTP 429 with `Retry-After` in seconds. | <https://docs.slack.dev/reference/methods/chat.postMessage>, <https://docs.slack.dev/apis/web-api/rate-limits> |
| App manifest | `display_information`, `features.bot_user`, `features.slash_commands` (`url` only in HTTP mode), `oauth_config.scopes.bot`, `settings.interactivity`, `settings.socket_mode_enabled`, `settings.org_deploy_enabled`, `settings.token_rotation_enabled`. | <https://docs.slack.dev/reference/app-manifest> |
| Node, pnpm | Node 22 is the target (ADR-0001). The local check used Node 24.15.0 and pnpm 11.1.1. | `node --version`, `pnpm --version` |

## Amended 2026-11-30

Checked against the code at `1892786` and CI before launch:

- **CI runs the slice.** Every "Nothing is pushed" and "CI has not run" line in As built predates the push. The `e2e` workflow runs `make e2e`, which includes `scripts/e2e-m5b.sh`, and it passed on `main` at `758e347` on 2026-11-30.
- **Socket Mode is opt-in, not the default.** `SLACK_MODE` defaults to `http` (`integrations/slack-bot/src/config.ts`), as the 2026-11-30 note under section 3 says. Socket Mode ran against a real workspace once, on 2026-12-09, for linking and the message shortcut. One run does not make it the default.
