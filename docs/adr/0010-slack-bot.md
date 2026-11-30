# 0010. The Slack bot: identity links, acting as a linked user, and a delivery outbox

- Status: Accepted. M5 slice B builds it against a fake Slack. No real Slack workspace has run it.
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
4. `authorize()` lets a delegated principal take only these actions, and each still passes its own rule as the user: `me.read`, `projects.list`, `projects.read`, `intents.check`, `intents.create`, `intents.read`, `questions.read`, `questions.answer`, `decisions.read`, and `decisions.review`, plus `slack.unlink` for itself. Everything else is denied: tokens, users, invites, integration tokens, project and threshold changes, sessions, claims, the merge check, and MCP.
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

Migration `00007` adds `slack_links`, `slack_link_codes`, and `slack_deliveries`. The app role gets `SELECT`, `INSERT`, and `UPDATE` on them, and `DELETE` on `slack_links` only, since unlinking removes the row. The audit chain records every link, replacement, and unlink.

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
