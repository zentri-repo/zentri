# Slack bot

The Zentri Slack bot lets people who never open a terminal work with Zentri from Slack. It is a translator between Slack and the coordinator's REST API, built on Slack Bolt with TypeScript and Node 22.19 or later. [ADR-0010](../../docs/adr/0010-slack-bot.md) records the design.

The bot decides nothing. It sends each request to the coordinator as the Slack user who made it, in the `Zentri-Slack-User` header, and the coordinator runs the same `authorize()` check as the CLI. A refusal comes back to that person as a private message. The coordinator also rate limits each Slack user, inside the bot token's own limit, to 1 request a second with bursts of 10, and `/zentri link` attempts count too. Past that limit the person sees "Too many requests. Try again in N s." with the wait the coordinator sent.

## What people can do

| In Slack | What happens |
| --- | --- |
| `/zentri link <code>` | Links your Slack account to your Zentri user. Get the code with `zt slack link`, or from an admin. |
| `/zentri request <project> <what you need>` | Checks the request against work in progress. New work is registered at once and waits in the queue until a lead, or its owner when an engineer, starts it with `zt start --queued <intent>`. Matching work shows the matches and a button for each choice the coordinator allows, such as merge or queue. |
| **Answer** on a question | Opens a form. Your answer goes to the agent that asked, and the message shows it. |
| **Approve** or **Reject** on a decision | Records your review. The message shows the outcome in place of the buttons. |
| **Dispatch** on a queued request | Sends the request to a factory runner as you ([ADR-0019](../../docs/adr/0019-factory-runner.md#slack-dispatch-as-built)). Only leads get the button, and the coordinator still checks that you may dispatch it. The message shows "Dispatched" in place of the button, or a private reply says why it could not. |
| **Add to Zentri context** on a message | Opens a form to pick one of your projects and a one-line title, then adds the message's text to that project's knowledge base as you ([ADR-0024](../../docs/adr/0024-curated-knowledge-base.md#f3-as-built)). Only engineers and above may add. The document starts "Added from Slack by @your-handle." and holds no Slack IDs, channel or time. Files and attachments are left out, and a message over 64 KiB is refused. The coordinator redacts secrets before it stores the text. The bot holds the text for 15 minutes, for you only, and never logs it. A private reply says how it went. |
| `/zentri unlink` | Removes the link. |
| `/zentri help` | Lists the commands. |

Questions and decisions arrive as direct messages from the app. So do the other notices Zentri keeps for you: someone watching your work instead of starting a duplicate, a duplicate escalated to you as a lead, queued work whose blocker ended, with the `zt start --queued` command that starts it, a request from Slack that a runner could do (to leads, with the Dispatch button), and the runner's outcome and pull request link for work you asked for. The coordinator keeps them in an outbox, and the bot leases them, posts them, and acknowledges each one. A message is delivered at least once, so a bot crash can post one twice. The coordinator deletes a delivery's record 30 days after it was queued.

## Set up the app

Never paste a token into chat or commit it. Put each value in its own file with mode `0600`.

1. Give the bot a public HTTPS origin, such as `https://zentri-bot.example.com`, that reaches its `PORT`. At <https://api.slack.com/apps>, choose **Create New App**, then **From a manifest**. Pick your workspace and paste [`manifest.yaml`](manifest.yaml) with `https://bot.example.com` replaced by that origin in both URLs. For Socket Mode, change instead the three lines that its comments name.
2. Install the app to the workspace. Save the **Bot User OAuth Token** (`xoxb-`) to a file such as `~/.zentri/slack/bot-token`.
3. For HTTP mode, the default, save the **Signing Secret** from **Basic Information** to `~/.zentri/slack/signing-secret`.
4. For Socket Mode, open **Basic Information**, then **App-Level Tokens**. Generate a token with the scope `connections:write` and save it (`xapp-`) to `~/.zentri/slack/app-token`. Socket Mode has run against real Slack once, for linking and the message shortcut, so it stays opt-in with `SLACK_MODE=socket`.
5. Read the team ID, the bot user ID, and the bot ID with `auth.test`. The header file keeps the token out of your shell history and out of `ps`.

   ```sh
   umask 077
   printf 'Authorization: Bearer %s\n' "$(cat ~/.zentri/slack/bot-token)" >slack.headers
   curl -sS -H @slack.headers https://slack.com/api/auth.test | jq '{team_id, user_id, bot_id}'
   rm slack.headers
   ```

6. Have a Zentri admin issue an integration token with the single scope `slack:act-as-verified-user`.

   ```sh
   umask 077
   printf 'Authorization: Bearer %s\n' "$(cat ~/zentri-admin-token)" >admin.headers
   curl -sS -H @admin.headers -H 'Content-Type: application/json' \
   	-d '{"label":"slack-bot","scope":"slack:act-as-verified-user"}' \
   	https://zentri.example.com/v1/integration-tokens | jq -r .token >~/.zentri/slack/zentri-token
   rm admin.headers
   ```

## Run the bot

```sh
pnpm --dir integrations/slack-bot install --frozen-lockfile
pnpm --dir integrations/slack-bot build
SLACK_TEAM_ID=T0123ABCD SLACK_BOT_ID=B0123ABCD SLACK_BOT_USER_ID=U0123ABCD \
	SLACK_BOT_TOKEN_FILE=~/.zentri/slack/bot-token \
	SLACK_SIGNING_SECRET_FILE=~/.zentri/slack/signing-secret PORT=3000 \
	ZENTRI_URL=https://zentri.example.com ZENTRI_TOKEN_FILE=~/.zentri/slack/zentri-token \
	node integrations/slack-bot/dist/main.js
```

The bot exits with code 2 and the event `config_invalid` when a setting is missing or malformed. The message names the variable and never its value. `SIGTERM` and `SIGINT` stop the outbox and the listener, then the bot exits.

## Configuration

Each secret is read from its variable or from the file that `<NAME>_FILE` names. Setting both is an error.

| Variable | Required | Default | Meaning |
| --- | --- | --- | --- |
| `SLACK_MODE` | no | `http` | `http` or `socket`. |
| `SLACK_BOT_TOKEN` | yes | | The bot token, `xoxb-`. |
| `SLACK_APP_TOKEN` | in Socket Mode | | The app-level token, `xapp-`. |
| `SLACK_SIGNING_SECRET` | in HTTP mode | | Verifies each request from Slack. |
| `PORT` | no | `3000` | The HTTP mode port. The bot serves `POST /slack/events`. |
| `SLACK_TEAM_ID` | yes | | The only workspace the bot answers. A request from another team gets 401 in HTTP mode and is dropped in Socket Mode. |
| `SLACK_BOT_ID`, `SLACK_BOT_USER_ID` | yes | | With these set, the bot makes no `auth.test` call at start. |
| `SLACK_API_URL` | no | Slack | Another Slack Web API base URL, such as the fake below. Response URLs must then share its origin. |
| `ZENTRI_URL` | yes | | The coordinator. |
| `ZENTRI_TOKEN` | yes | | The integration token from step 6. |
| `POLL_INTERVAL_MS` | no | `2000` | How long the outbox waits after a short batch. It backs off up to 60 seconds while the coordinator is down. |

The bot logs JSON lines on stdout. They carry request IDs, action names, outcomes, delivery IDs, and error types. They carry no message text and no token.

## Try it against the fake Slack

`dist/fake/serve.js` is a fake Slack Web API for local runs and tests. It answers `chat.postMessage`, `chat.update`, `views.open`, and `auth.test` under `/api/`, and it records each call.

| Route | Purpose |
| --- | --- |
| `GET /_calls` | Lists the recorded calls as `{"calls": [{"method", "args", "authorized"}]}`. Tokens are dropped. |
| `POST /_fail` | Fails the next calls to a method. The body is `{"method", "count", "status", "retry_after", "error"}`. Status 200 answers `{"ok": false, "error"}`. Any other status answers with that status, and `retry_after` becomes the `Retry-After` header. |
| `POST /_reset` | Clears the calls and the failures. |
| `POST /response/<id>` | A response URL. Each post is recorded as the method `response_url`. |

`dist/fake/send.js` sends a signed request to a bot in HTTP mode, as Slack would. It reads the signing secret from a file. `--forge` signs with a wrong secret, `--skew=N` moves the timestamp by N seconds (the `=` form lets N be negative), and `--replay` sends the same signed request twice. It prints one JSON line per response.

```sh
node integrations/slack-bot/dist/fake/serve.js --port 3999 &
node integrations/slack-bot/dist/fake/send.js command --text 'request web Add a dark mode toggle' \
	--bot http://127.0.0.1:3000/slack/events --secret-file ~/.zentri/slack/signing-secret \
	--team T0123ABCD --user U0123ALICE --slack http://127.0.0.1:3999
curl -sS http://127.0.0.1:3999/_calls | jq .
```

Run the bot in HTTP mode with `SLACK_API_URL=http://127.0.0.1:3999/api/` for this. `send.js action --action-id ID --value V` clicks a button, and `send.js view --metadata JSON --value TEXT` submits the answer form.

## Develop

`make build test lint` builds, tests, and lints the bot with the rest of the repository. Inside this folder, `pnpm test` runs the Vitest suite and `pnpm lint` runs ESLint, `tsc --noEmit`, and Prettier. The tests run the real Bolt app, the HTTP receiver, and the Web API client against the fake Slack and a fake coordinator. `scripts/e2e-m5b.sh`, in `make e2e`, runs the built bot between the fake Slack and the real coordinator. The handler, outbox, and receiver tests check that no log line holds a secret.

Socket Mode is not covered by the tests, because its client cannot be pointed at the fake. Pending work requests live in the bot's memory for 15 minutes, so a restart drops them and the person asks again.
