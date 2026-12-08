# 0025. Factory metrics: run outcomes the coordinator keeps, and pull request facts the GitHub App reports

- Status: Accepted (M9 slice G, as built on 2026-12-07)
- Date: 2026-12-07
- Deciders: owner (chose the M9 direction on 2026-12-02, [ROADMAP](../plan/ROADMAP.md#m9-the-software-factory))

## Context

Slice G asks `zt stats` to answer how the factory is doing:

- lead time from request to pull request to merge;
- auto-merged against human-merged pull requests;
- human review minutes, runs per request, and outcomes;
- runs by provider kind.

The coordinator holds part of this already. Every runner run is a session with `runner_id`, `intent_id` and `provider_kind` (ADR-0019, D1). A request is an intent, and `intents.created_at` is when it was made. `run_pull_requests` holds when the GitHub App opened each run's pull request (`opened_at`, D3). How a run ended lives only in the audit log, as the `outcome` of `run.finish`.

The rest happens on GitHub, where the coordinator never looks: whether a pull request merged, when, whether auto-merge merged it, and who reviewed it. The GitHub App already receives signed `pull_request` webhooks for the merge check (ADR-0008) and holds a `runs:pr` token to open run pull requests (D3). It does not report anything back, and it is not subscribed to `pull_request_review`.

Webhook payloads are untrusted. A payload holds logins, titles, bodies and review comments. Zentri must not store that text, and must not let a forged or replayed event bend a number.

The owner's rule for this slice is that a metric with no data source shows as unavailable, never as zero.

## Decision

1. **Run outcomes on the session.** `sessions.run_outcome` (migration 00027) keeps the outcome a runner reports at finish: `done`, `failed` or `needs_human`. It is `NULL` for a run that is still going and for one the coordinator ended because it went silent or passed its deadline, which ends `abandoned`. Migration 00027 fills it for earlier runs from the latest `run.finish` audit row of each session.

2. **The App reports, the coordinator decides what to keep.** When it has its `runs:pr` token, the App reports run pull requests to `POST /v1/integrations/github/pull-requests/events`, a route that needs the `runs:pr` scope (`run_pull_requests.event`). It reports:
   - after every `pull_request` action, the state: GitHub's `updated_at`, `closed_at`, `merged_at`, whether `auto_merge` is set, the kind of account in `merged_by` (`user` for a GitHub `User`, `bot` for anything else), and a ready time. The ready time is `created_at` for a pull request opened as ready, or `updated_at` for `ready_for_review`. Other actions carry none.
   - after `pull_request_review` actions `submitted` and `dismissed`, by an account of type `User`: the review ID, its state (`approved`, `changes_requested`, `commented` or `dismissed`) and `submitted_at`. A pending review, an edit, and a bot's review are not reported.

   The App reports only a pull request whose head is a run branch (`zentri/<slug>-<8 hex>`) in the same repository, in a repository its map names. It decodes typed fields only. No login, title, body, comment or label leaves the App, and the coordinator has no column to hold one. The merge check still runs on its four actions, after the report.

3. **Only pull requests the coordinator queued.** An event names its project, branch and number. The coordinator finds the newest `run_pull_requests` row of that project and branch in the token's org. Once the App has acked the row, the number must match too. Anything else is 404, and the App logs it and moves on. Every time in an event must fall between five minutes before the row was created and five minutes after now, else 400.

4. **Idempotent and ordered by GitHub.** GitHub may redeliver an event or send two out of order.
   - A state applies only when its `updated_at` is no older than the last one applied (`github_at`). An older state may still lower `ready_at`, and does nothing else.
   - A merge is final. No state after it changes the row.
   - Reviews are keyed by GitHub's review ID. A repeat is a no-op, and a dismissal changes the stored state to `dismissed`.
   - A pull request keeps at most 200 reviews. Later ones are dropped.
   - The reply says whether anything changed (`applied`). A merge is audited as `run.pull_request` with `outcome: merged` and its kind.

5. **Merge kind from GitHub's own fields.** At the merge, `merge_kind` is:
   - `auto` when the merging event or any earlier one had `auto_merge` set;
   - `human` when `merged_by` is a `User`;
   - `other` for a bot or app merger, such as a merge queue.

   GitHub merges an auto-merge pull request as the person who turned auto-merge on, so `merged_by` alone would call it human. The earlier `auto_merge_enabled` event is what tells them apart. Zentri never guesses from timing.

6. **Human review minutes, defined.** For a run pull request merged in the window, the time from ready for review (`ready_at`) to the last `approved` review submitted at or before the merge. A dismissed approval does not count. It is wall-clock time a pull request waited for approval, not time a person spent reading. A pull request merged with no approval counts in `merged_without_approval` and adds no time. One with no known ready time adds no time.

7. **The factory section.** `GET /v1/projects/{project_id}/stats` gains `factory`, on the same `days` window and `StatsRead` (viewer) authorization:

   | Field | Source | In the window |
   |---|---|---|
   | `runs.total`, `requests`, `max_per_request` | runner sessions and their intents | sessions created |
   | `runs.outcomes` | `run_outcome`, else `abandoned` is `lost`, else `running` | sessions created |
   | `runs.provider_kinds` | `sessions.provider_kind` | sessions created |
   | `pull_requests` | `run_pull_requests.status` | rows created |
   | `lead_time.request_to_pr` | `opened_at - intents.created_at` | opened |
   | `lead_time.pr_to_merge` | `merged_at - opened_at` | merged |
   | `lead_time.request_to_merge` | `merged_at - intents.created_at` | merged |
   | `merges` | `merge_kind`, and `closed_at` with no merge | merged or closed |
   | `human_review` | `run_pr_reviews` | merged, and reviews submitted |

   Each lead time is a count with a median and 90th percentile in seconds, absent when the count is 0. `pr_to_merge`, `request_to_merge` and `merges` are `null` until the App has reported a state for some run pull request of the project. `human_review` is `null` until it has reported a review. `zt stats` prints `unavailable` and the reason for each `null`, and `none in the window` for an empty distribution.

8. **Storage.** Migration 00027 adds `ready_at`, `closed_at`, `merged_at`, `merge_kind`, `auto_merge` and `github_at` to `run_pull_requests`, and the table `run_pr_reviews` (review ID, session, org, project, state, submitted time). Checks hold the merge kind and review state to their sets, keep `merged_at` and `merge_kind` together, make a merge imply a close, and leave every GitHub column empty until `github_at` is set. `zentri_app` may insert reviews and update only their state, and deletes nothing.

## Consequences

- `zt stats` answers the slice's questions for any project whose App has the `runs:pr` token and the Pull request review event. Without them, the GitHub numbers say why they are missing.
- The owner must subscribe the App to **Pull request review** for review numbers. The App needs no new permission: Pull requests read, which it has, covers both events.
- Numbers start when the App starts reporting. A pull request merged before then has no merge time, and no backfill reads GitHub's API.
- `pr_to_merge` starts at `opened_at`, when the App acked the pull request, so it includes any time as a draft. `ready_to_approval` starts at the ready time instead.
- A missed webhook leaves a fact missing, not wrong: GitHub's own redelivery fills it in, and a later state carries everything an earlier one did. A missed `opened` leaves `ready_at` empty, which leaves that pull request out of `ready_to_approval`.
- `auto` depends on GitHub's `auto_merge` field. If GitHub clears it before the `closed` event, an auto-merge whose `auto_merge_enabled` event was missed counts as `human`.
- The route trusts the App's token. An App token holder can report a merge that did not happen, for a run pull request of its own org. That is the same trust as opening the pull request (D3).
- Spend across projects stays in `ee/` and is not built.

## Alternatives considered

- **Poll GitHub's API from the coordinator.** It would backfill history, but the coordinator would need a GitHub credential, which it never holds (ADR-0019). The App already has one and already receives the events.
- **A new integration scope for metrics.** A separate `runs:events` token would let a team report without opening pull requests, but there is no such team: only the App that opens a run pull request can report on it. One more token is one more secret to place.
- **Store the raw webhook payload.** It would let a later version compute new numbers, at the cost of storing logins, titles and review text from GitHub. The owner's rule is to keep only what a metric needs.
- **Infer auto-merge from timing,** such as a merge within seconds of the last check. It guesses, and it is wrong for a person who merges quickly. GitHub states it in `auto_merge`.
- **Human review minutes as time between the first and last review.** It reads like effort but is not effort either, and it is undefined for a single approval. Time from ready to approval is what a requester waits for, and it is defined for every approved pull request.
- **Zero for an unreported metric.** It would read as "no merges" when it means "no data". Null with a reason is honest.
