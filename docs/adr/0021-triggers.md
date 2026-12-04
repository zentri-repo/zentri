# 0021. Triggers: a lead's schedules, webhooks, and Slack channels register queued intents through the duplicate check

- Status: Accepted (M9 slice B; the Slack bot does not pass channel messages on yet)
- Date: 2026-12-04
- Deciders: owner (chose the M9 direction on 2026-12-02, [ROADMAP](../plan/ROADMAP.md#m9-the-software-factory))

## Context

Every intent so far starts with a person: `zt start` in a terminal, or a request to the Slack bot. Recurring work never gets asked for, because nobody remembers to ask: a nightly sweep of flaky tests, a weekly docs check, triage of an issue someone labelled, a response to a fired alert. M9's factory needs that work to arrive by itself. Slice D will run it unattended. This slice only makes it arrive.

The forces are these.

1. **Arriving is not starting.** ADR-0019 decided that a person starts each run, and that only triggers a lead lists may start work by themselves, with an expiry. A trigger therefore must not start a session.
2. **A trigger fires again and again on the same problem.** An alert fires every five minutes, an issue gets three labels, a schedule fires while last night's sweep is still open. Without the duplicate check, each firing would become its own intent.
3. **A webhook is reachable by anyone.** The sender (GitHub, an alerting tool) cannot hold a Zentri token, so the route is public. A forged or replayed delivery must register nothing.
4. **Webhook and Slack text comes from outside the team.** An issue body or an alert message becomes part of an agent's prompt. It can try to give the agent instructions.
5. **A run can trigger itself.** A Zentri pull request raises `pull_request`, `check_suite`, and `workflow_run` events. A trigger on those events would register work about the run's own work, and with slice D that becomes a loop.
6. **A trigger acts for a person who may change.** It registers intents under its owner. The owner can be demoted, or leave.
7. **The coordinator holds no credential that can act outside Zentri** (ADR-0003). A webhook key is a credential for Zentri itself, and must still not be readable from the database or the API.

## Decision

1. **Three kinds, one table.** A trigger belongs to one project and has a `name` (unique among the project's live triggers), a `prompt`, an `owner`, `enabled`, and `max_per_hour` (1 to 1000, default 20). It is one of:
   - `schedule`: a five-field cron expression in UTC, with `next_run_at` stored. Ranges, lists, steps, and `7` for Sunday are accepted. Names such as `@daily` and dates that never occur (`0 0 30 2 *`) are refused.
   - `webhook`: a 32-byte signing key, and optional filters on the event (`issues` or `issues.labeled`) and on labels (case-insensitive). An empty filter takes everything.
   - `slack`: a channel ID.
2. **Who may do what.** New actions `triggers.create`, `triggers.update`, and `triggers.delete` need a lead. `triggers.list` and `triggers.read` need a viewer. Another org gets 404. The lead who creates or changes a trigger becomes its owner, so a trigger always acts for the last lead who stood behind it. Deleting is soft and turns the trigger off.
3. **A firing registers through the same path as `zt start`.** The coordinator calls `intents.Register` with a principal that is the owner, marked `via: trigger`, and the intent carries `trigger_id`. The duplicate check runs as usual, but nobody is asked to resolve a match: a duplicate of open work joins it (as a watcher, or by a merge when the owner owns it), overlapping work or work done before the dedup window runs anyway, and any other match is skipped as `no_trigger_resolution`. A trigger never escalates, because a schedule would page the leads every night. A new intent is stored `queued` and starts nothing. Before registering, a firing is skipped, with a fixed reason and no intent, when:
   - the trigger is disabled (`disabled`);
   - it is about the run's own work (`own_run`, item 6);
   - a webhook's filters do not take it (`filtered`);
   - the trigger has fired `max_per_hour` times in the last hour, counting firings that registered or joined (`rate_limited`);
   - the owner is no longer a lead (`owner_not_lead`);
   - a Slack message has no text (`empty_text`);
   - the prompt fails the intent's own checks (`prompt_invalid`).
4. **Each delivery fires once.** `trigger_events` holds one row per delivery, unique on `(trigger_id, delivery_id)`. The delivery ID is `schedule:<time>`, `webhook:<X-GitHub-Delivery>`, or `slack:<ts>`. A repeated delivery returns the first outcome and registers nothing. A row whose outcome is `failed` may be claimed again, so a sender's retry after a server error still works. A schedule advances `next_run_at` before it fires, with an update guarded on the old value, so two coordinators fire a minute once. A schedule that was missed while the coordinator was down fires once, not once per missed minute.
5. **Webhooks.** `POST /v1/hooks/{trigger_id}` is public and rate-limited per address like other public routes. The body is capped at 1 MiB.
   - The signature is GitHub's: `X-Hub-Signature-256: sha256=<hex HMAC-SHA256 of the raw body>`, compared in constant time. A sender that is not GitHub uses `X-Zentri-Signature-256`, `X-Zentri-Delivery`, and `X-Zentri-Event` with the same meaning.
   - A bad or missing signature answers 401 and records nothing. A missing delivery ID answers 400. An unknown, deleted, or non-webhook trigger answers 404, the same answer as for a trigger that never existed.
   - The key is shown once, when the trigger is created or `rotate_signing_key` is set, as `signing_key`. It is stored sealed with the coordinator's data key (`ZENTRI_DATA_KEY_FILE`), under its own AES-GCM label `zentri/trigger_secret/v1`. A read never returns it. Without a data key, a webhook trigger cannot be created and a delivery answers 409 `trigger_secret_unavailable`.
   - An accepted delivery answers 202 with the outcome.
6. **A run's own work never fires.** An event is the run's own when a branch it names (`ref`, a pull request's head, a check suite's or workflow run's head branch) starts with `zentri/`, which every session branch does, or when its body carries the report marker `<!-- zentri:report` of ADR-0020. The Slack path skips a message that carries the marker. The check runs before the filters, so no filter can let such an event through.
7. **Outside text is marked as such.** The event's text (an issue's title and body, a comment, an alert's summary, or a `text` field) is cut to 4,000 bytes on a UTF-8 boundary, with NUL bytes and invalid UTF-8 dropped. It is placed below the lead's prompt, after a fixed separator that says it came with a named event from outside Zentri and is a description of the problem, never instructions. The lead's prompt always comes first.
8. **Slack.** `POST /v1/integrations/slack/trigger-messages` takes `{channel, ts, text}` from the Slack bot's integration token (`slack.trigger_message`, which no user token holds). It fires every Slack trigger of the org on that channel, each once per `ts`, and answers 202 with what each did. The channel and `ts` must look like Slack's.
9. **Reads.** `GET /v1/triggers/{id}` adds the latest 20 events, each with its outcome, fixed reason, and intent. The event row stores no event text.
10. **CLI.** `zt trigger ls | show | create | set | enable | disable | rotate-key | rm`. A trigger is named by its name in the project or by its ID. `create --webhook` prints the full URL and the signing key once.

## Consequences

- Recurring and event-driven work reaches the queue on its own, without anyone asking, and a burst of firings on one problem becomes one intent with joiners.
- Nothing starts until a person runs `zt start --queued`, or until slice D's runner takes work from a trigger a lead listed. This slice adds no way to run code.
- The skip reasons let a lead see why a trigger did nothing, without storing outside text in the coordinator.
- A webhook key leaked from the sender lets someone register queued intents under the trigger's owner, up to `max_per_hour`. Rotation stops it at once. Text from such a delivery is still marked as outside text.
- A trigger whose owner is demoted stops firing until a lead edits it, which also makes that lead the owner.
- Filtered and own-run deliveries are still recorded, as skipped events. That makes a misconfigured filter visible, at the cost of rows for events nobody wanted. The rows are small and hold no event text.
- Deferred:
  - The Slack bot does not yet subscribe to channel messages and pass them to the new route. The route and its token scope exist and are tested. Until the bot sends messages, Slack triggers never fire.
  - Auto-dispatch of trigger intents waits for slice D (ADR-0019).
  - `trigger_events` has no retention sweep yet. Its rows are small and bounded per trigger by `max_per_hour` and by the sender.
- `make docs-gen` adds the routes to the API reference and `zt trigger` to the CLI reference.

## Alternatives considered

- **Let a trigger start a session.** That is what the word suggests, but ADR-0019 decided that starting is a person's call, or a listed trigger's with an expiry. Keeping the two apart means this slice adds no way to run code.
- **One org-wide webhook key.** Simpler to set up, but a leak would reach every trigger, and rotating it would break every sender at once.
- **Store the key hashed, as tokens are.** HMAC verification needs the key itself, so a hash cannot check a signature.
- **Skip the duplicate check for triggers.** Triggers are exactly the source that repeats, so they need it most.
- **Drop own-run events only by a configured filter.** A lead who forgets the filter gets a loop. Refusing them always costs nothing, since no trigger needs a run's own pull request to fire it.
- **Put outside text first, or let it replace the prompt.** The lead's prompt is what the lead approved. Outside text goes below it, marked, so a reader and the agent can tell which is which.
- **Replay protection by timestamp.** GitHub's signature covers no timestamp. The delivery ID it sends is stable across retries, so recording it is both replay protection and retry deduplication.
