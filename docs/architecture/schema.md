<!-- SPDX-License-Identifier: Apache-2.0 -->

# Coordinator schema

The coordinator's Postgres schema as of M5 slice B: slice A, the Slack tables, the model router, and the user skill level grant. The source of truth is the migrations: [`00001_coordinator_core.sql`](../../server/migrations/00001_coordinator_core.sql), [`00002_intents.sql`](../../server/migrations/00002_intents.sql), [`00003_judge_cosine.sql`](../../server/migrations/00003_judge_cosine.sql), [`00004_mcp_notices.sql`](../../server/migrations/00004_mcp_notices.sql), [`00005_plans_snapshots.sql`](../../server/migrations/00005_plans_snapshots.sql), [`00006_questions_decisions.sql`](../../server/migrations/00006_questions_decisions.sql), [`00008_model_router.sql`](../../server/migrations/00008_model_router.sql), [`00009_user_skill_level.sql`](../../server/migrations/00009_user_skill_level.sql), and [`00010_slack.sql`](../../server/migrations/00010_slack.sql). There is no `00007`. The design is in [ADR-0005](../adr/0005-coordinator-persistence-claims-audit.md), [ADR-0006](../adr/0006-intent-pipeline.md), [ADR-0007](../adr/0007-mcp-and-agent-adapters.md), [ADR-0009](../adr/0009-questions-decisions-approvals.md), [ADR-0010](../adr/0010-slack-bot.md), and [ADR-0011](../adr/0011-model-router.md).

## Entity relationships

```mermaid
erDiagram
    orgs ||--o{ projects : owns
    orgs ||--o{ users : employs
    orgs ||--o{ tokens : scopes
    users ||--|| user_profiles : describes
    users ||--o{ invites : "invited as"
    users ||--o{ invites : "created by"
    users ||--o{ sessions : runs
    users ||--o{ tokens : holds
    projects ||--o{ sessions : hosts
    projects ||--o{ file_claims : "paths of"
    projects ||--o{ tokens : "session tokens for"
    sessions ||--o{ file_claims : holds
    sessions ||--o| claim_rate_buckets : "charged in"
    sessions ||--o{ notices : receives
    sessions ||--o| tokens : "bound to"
    projects ||--o{ intents : "work in"
    users ||--o{ intents : starts
    users ||--o{ notices : receives
    intents ||--o{ sessions : "run by"
    intents ||--o{ intents : "matched or forked from"
    projects ||--o| intent_thresholds : overrides
    sessions ||--o{ plans : submits
    sessions ||--o{ session_snapshots : sends
    session_snapshots ||--o{ session_symbols : lists
    projects ||--o{ symbol_doc_embeddings : "doc vectors of"
    sessions ||--o{ questions : asks
    users ||--o{ questions : "routed to"
    intents ||--o{ questions : "asked for"
    questions ||--o| answers : "answered by"
    users ||--o{ answers : gives
    answers ||--o{ answers : "reused as"
    sessions ||--o{ decisions : proposes
    intents ||--o{ decisions : "decided for"
    decisions ||--o| decision_reviews : "reviewed by"
    users ||--o{ decision_reviews : reviews
    decisions ||--o{ decisions : supersedes
    intents ||--o{ prd_revisions : "PRD of"
    sessions ||--o{ prd_revisions : writes
    projects ||--o| project_routers : "routes with"
    users ||--o{ project_routers : "set by"
    sessions ||--o| session_routes : "started on"
    projects ||--o{ session_routes : counts
    users ||--o| slack_links : "linked as"
    users ||--o{ slack_link_codes : "redeemed for"
    users ||--o{ slack_deliveries : "sent to"

    orgs {
        uuid id PK
        text name UK
        timestamptz created_at
    }
    projects {
        uuid id PK
        uuid org_id FK
        text name "unique per org"
        boolean case_insensitive_paths
        boolean edits_fail_open
        timestamptz created_at
    }
    users {
        uuid id PK
        uuid org_id FK
        text handle "unique per org"
        text role "viewer, requester, engineer, lead, admin"
        text skill_level "plain or technical, nullable: the role decides"
        timestamptz created_at
    }
    user_profiles {
        uuid user_id PK, FK
        text display_name
        text email "nullable"
        timestamptz updated_at
    }
    invites {
        uuid id PK
        uuid user_id FK
        bytea code_hash UK "SHA-256 of the code"
        uuid created_by FK
        timestamptz created_at
        timestamptz expires_at
        timestamptz redeemed_at "nullable"
    }
    sessions {
        uuid id PK
        uuid project_id FK
        uuid user_id FK
        uuid intent_id FK "nullable"
        text status "starting ... abandoned"
        text activity "nullable, at most 120 characters"
        timestamptz created_at
        timestamptz last_heartbeat_at
        timestamptz ended_at "set only in a terminal state"
        text skills_version "nullable, 24 lowercase hex digits"
        text run_outcome "nullable: done, failed, needs_human"
    }
    tokens {
        uuid id PK
        uuid org_id FK
        text kind "user, session, admin, integration, runner, browser"
        bytea hash UK "SHA-256 of the token"
        text display_prefix
        text label
        uuid user_id FK "null only for integration"
        uuid session_id FK "set only for session"
        uuid project_id FK "set only for session"
        text_array scopes
        timestamptz created_at
        timestamptz expires_at "null only for admin"
        timestamptz last_used_at
        timestamptz revoked_at
    }
    file_claims {
        uuid id PK
        uuid project_id FK
        uuid session_id FK
        text path "normalized by pkg/paths"
        text mode "write"
        timestamptz acquired_at
        timestamptz expires_at
        timestamptz released_at "null while active"
        text release_reason "explicit, session_end, expired, waiting_human"
    }
    notices {
        uuid id PK
        uuid session_id FK "exactly one of session_id, user_id"
        uuid user_id FK
        text kind "claim_conflict ... intent_unblocked"
        jsonb payload
        text dedup_key "nullable, folds repeats"
        integer count
        timestamptz created_at
        timestamptz delivered_at "nullable, shown in a digest"
        timestamptz acked_at "nullable"
    }
    intents {
        uuid id PK
        uuid project_id FK
        uuid user_id FK
        text status "active, queued, watching, escalated, done, abandoned, merged"
        text class "new, active_duplicate, already_done, partial_overlap"
        text resolution "nullable"
        uuid matched_intent_id FK "nullable"
        uuid fork_of FK "nullable, the root of the fork family"
        text ticket_ref "nullable"
        text_array touched_areas "normalized by pkg/paths"
        text normalized_text
        text summary "nullable, from the LLM"
        vector embedding "768 dimensions, nullable"
        text embedding_model "set whenever embedding is"
        bytea raw_prompt "nullable, AES-256-GCM"
        text extractor "heuristic, heuristic+llm"
        text_array degraded_steps
        timestamptz created_at
        timestamptz ended_at "set only in a terminal state"
    }
    intent_thresholds {
        uuid project_id PK, FK
        double duplicate_cosine "NULL means the default"
        double partial_cosine
        double area_jaccard
        integer dedup_window_ms
        double dedup_cosine
        double judge_cosine
        text_array ticket_patterns
        timestamptz updated_at
    }
    plans {
        uuid id PK
        uuid session_id FK
        uuid project_id FK
        text summary "redacted"
        jsonb steps "array of strings, redacted"
        text_array files "normalized, a trailing / is a directory"
        jsonb symbols "array of kind, name, normalized"
        vector embedding "768 dimensions, nullable"
        text embedding_model "set whenever embedding is"
        boolean redacted
        timestamptz created_at
    }
    session_snapshots {
        uuid id PK
        uuid session_id FK
        uuid project_id FK
        text base_commit "40 or 64 hex"
        jsonb numstat
        text_array paths "the numstat paths"
        text patch "redacted, at most 512 KiB"
        boolean patch_truncated
        boolean redacted
        timestamptz created_at
    }
    session_symbols {
        uuid id PK
        uuid snapshot_id FK
        uuid session_id FK
        uuid project_id FK
        text kind "func, type, component, route, table, migration"
        text name
        text normalized "recomputed by the coordinator, trigram index"
        text path
        text lang
        text signature
        text doc
        bytea doc_key "SHA-256 of the doc text a scorer read, nullable"
        timestamptz created_at
    }
    questions {
        uuid id PK
        uuid org_id FK
        uuid project_id FK
        uuid session_id FK
        uuid intent_id FK "nullable"
        uuid asked_by FK "the session's owner"
        uuid recipient_id FK
        text kind "product or technical"
        text answer_floor "lowest role that may answer"
        text text "after the secret scan"
        text context "nullable"
        text_array options "at most 6"
        boolean blocking
        text phrased_text "what the recipient reads"
        text phrased_for "plain or technical"
        text phrased_by "template or llm"
        boolean redacted
        vector embedding "768 dims, nullable"
        text embedding_model "nullable"
        text status "open, answered, expired"
        timestamptz created_at
        timestamptz remind_at
        timestamptz escalate_at
        timestamptz expire_at
        timestamptz reminded_at "nullable"
        timestamptz escalated_at "nullable"
        timestamptz closed_at "nullable"
    }
    answers {
        uuid id PK
        uuid question_id FK "unique"
        text source "human or reuse"
        uuid answered_by FK "human only"
        uuid reused_from FK "reuse only, a human answer"
        float8 similarity "reuse only"
        integer option_index "1 to 6, nullable"
        text text
        boolean redacted
        timestamptz created_at
    }
    decisions {
        uuid id PK
        uuid org_id FK
        uuid project_id FK
        uuid session_id FK
        uuid intent_id FK "nullable"
        uuid proposed_by FK "the session's owner"
        text title
        text context
        text decision
        text consequences
        text alternatives "nullable"
        text risk "low or high, never below risk_stated"
        text risk_stated "what the agent said"
        text risk_reason "nullable, why the floor raised it"
        text status "proposed, accepted, rejected, superseded"
        uuid supersedes FK "nullable"
        boolean redacted
        vector embedding "768 dims, nullable"
        text embedding_model "nullable"
        timestamptz created_at
        timestamptz reminded_at "nullable"
        timestamptz decided_at "nullable"
    }
    decision_reviews {
        uuid id PK
        uuid decision_id FK "unique"
        uuid proposed_by FK "with decision_id, from decisions"
        uuid reviewer_id FK
        text verdict "approved or rejected"
        text comment "nullable"
        boolean redacted
        timestamptz created_at
    }
    prd_revisions {
        uuid id PK
        uuid project_id FK
        uuid intent_id FK
        integer revision "unique per intent, from 1"
        text title
        text body
        uuid session_id FK
        uuid author_id FK
        boolean redacted
        timestamptz created_at
    }
    project_routers {
        uuid project_id PK, FK
        boolean enabled "no row means off"
        jsonb config "models per agent, extra terms, llm"
        timestamptz updated_at
        uuid updated_by FK
    }
    session_routes {
        uuid session_id PK, FK
        uuid project_id FK
        text agent "claude, codex, opencode"
        text auth "api_key or subscription"
        text tier "cheap or frontier, nullable"
        text model "set exactly when not skipped"
        text rule "nullable"
        text classifier "rules or llm, nullable"
        text skipped "subscription, no_model, no_prompt, nullable"
        timestamptz created_at
    }
    slack_links {
        uuid user_id PK, FK
        uuid org_id FK
        text slack_team_id "unique per org with slack_user_id"
        text slack_user_id
        timestamptz linked_at
        uuid linked_by FK "who minted the code"
    }
    slack_link_codes {
        uuid id PK
        uuid org_id FK
        uuid user_id FK
        bytea code_hash UK "SHA-256"
        uuid created_by FK
        timestamptz created_at
        timestamptz expires_at "created_at plus 10 minutes"
        timestamptz used_at "nullable"
    }
    slack_deliveries {
        uuid id PK
        uuid org_id FK
        uuid user_id FK
        text slack_team_id "the link when it was written"
        text slack_user_id
        text kind "the notice kind"
        text text
        jsonb payload "the notice payload"
        text status "pending, delivered, dead"
        integer attempts
        timestamptz next_attempt_at
        timestamptz leased_until "nullable"
        uuid lease_id "nullable"
        text last_error_type "nullable"
        timestamptz created_at "pruned 30 days on"
        timestamptz delivered_at "nullable"
    }
    audit_log {
        bigint seq PK
        timestamptz at
        text actor_kind
        uuid actor_id
        text action
        uuid project_id
        text target_kind
        text target_id
        jsonb detail
        bytea prev_hash
        bytea hash
    }
    symbol_doc_embeddings {
        uuid project_id PK, FK
        text model PK "doc-lexical-v1 or the embedder"
        bytea doc_key PK "SHA-256 of the doc text, 32 bytes"
        vector embedding "768 dimensions"
        timestamptz created_at
    }
    claim_rate_buckets {
        uuid session_id PK, FK
        float8 tokens "at least 0"
        timestamptz updated_at "pruned an hour on"
    }
    license {
        boolean id PK "always true, so one row"
        bytea file "the signed license file"
        timestamptz installed_at
    }
```

`audit_log` has no foreign keys on purpose. Its rows outlive what they describe, and a reference would block the history from staying intact.

## Rules the database enforces

| Rule | Constraint |
| --- | --- |
| One active claim per path in a project | `file_claims_one_active_idx`, unique on `(project_id, path) WHERE released_at IS NULL` |
| A released claim has a reason, and an active one has none | `file_claims_released_with_reason` |
| `ended_at` is set exactly when the session is terminal | `sessions_ended_at_terminal` |
| Only integration tokens have no user | `tokens_owner` |
| Session tokens name their session and project, and no other kind does | `tokens_session_binding` |
| Every token except admin expires | `tokens_expiry` |
| Token and invite hashes are 32 bytes | `tokens_hash_length`, `invites_code_hash_length` |
| Enumerations match the Go types in `server/internal/domain` | `*_check` constraints, compared by `TestEnumsMatchMigrations` |
| Handles and project names are lowercase slugs | `users_handle_format`, `projects_name_format` |
| `ended_at` is set exactly when the intent is `done`, `abandoned`, or `merged` | `intents_ended_at_terminal` |
| A vector always names its model | `intents_embedding_has_model` |
| An intent is not its own fork | `intents_fork_not_self` |
| A notice goes to one session or one user, never both | `notices_one_recipient` |
| One unacked notice per session and dedup key, whose `count` grows on a repeat | `notices_dedup_idx`, `notices_count_positive` |
| A session's activity is at most 120 characters | `sessions_activity_length` |
| A plan's steps and symbols are arrays, and its embedding names its model | `plans_steps_array`, `plans_symbols_array`, `plans_embedding_has_model` |
| A snapshot's base commit is a full SHA-1 or SHA-256 hex ID, and its numstat is an array | `session_snapshots_base_commit_hex`, `session_snapshots_numstat_array` |
| A user's reading level is `plain`, `technical`, or unset | `users_skill_level_check` |
| `closed_at` is set exactly when a question is `answered` or `expired` | `questions_closed_at_terminal` |
| A question's deadlines come in order: created, remind, escalate, expire | `questions_deadlines_ordered` |
| A question has at most 6 options, and an answer's option is 1 to 6 | `questions_options_max`, `answers_option_index_range` |
| A question's or decision's vector names its model | `questions_embedding_has_model`, `decisions_embedding_has_model` |
| A question has at most one answer | `answers_question_unique` |
| A person's answer names who gave it and nothing else. A reused answer names the answer it copies and its cosine, and no person | `answers_source_shape` |
| A decision's risk is never lower than the agent stated | `decisions_risk_never_lowered` |
| `decided_at` is set exactly when a decision is no longer `proposed` | `decisions_decided_at_set` |
| A decision does not supersede itself | `decisions_supersedes_other` |
| A decision has at most one review | `decision_reviews_decision_unique` |
| Nobody reviews a decision they proposed. The review carries the proposer through the composite foreign key `(decision_id, proposed_by)` to `decisions (id, proposed_by)`, so the check cannot be fed a wrong proposer | `decision_reviews_decision_fk`, `decision_reviews_not_proposer`, `decisions_id_proposer_unique` |
| A PRD revision number is positive and unique per intent | `prd_revisions_revision_positive`, `prd_revisions_intent_revision_unique` |
| A route has a tier, a rule, and a classifier together or none of them, and none only when it had no prompt to read | `session_routes_classified`, `session_routes_unclassified_no_prompt` |
| A route names a model exactly when it was not skipped, and a subscription route is always skipped | `session_routes_model_applied`, `session_routes_subscription_skipped` |
| A Zentri user has at most one Slack link, and a Slack user at most one per org | `slack_links_pkey`, `slack_links_slack_user_unique` |
| Slack IDs have Slack's shape, `T…` for a team and `U…` or `W…` for a user | `slack_links_team_format`, `slack_links_user_format` |
| A link code hash is 32 bytes and unique | `slack_link_codes_code_hash_length`, `slack_link_codes_code_hash_unique` |
| `delivered_at` is set exactly when a delivery is `delivered`, and its payload is an object | `slack_deliveries_delivered_at`, `slack_deliveries_payload_object` |

`plans`, `session_snapshots`, `session_symbols`, and `symbol_doc_embeddings` are insert-only. The newest row by `(created_at, id)` is a session's current plan or snapshot, and a symbol belongs to the snapshot that listed it.

`answers`, `decision_reviews`, and `prd_revisions` are insert-only too. The newest revision of an intent is its PRD. `questions` and `decisions` change only in the columns their state changes write, and every such `UPDATE` names the state it leaves in its `WHERE`. An answer moves a question from `open` to `answered`, a review moves a decision from `proposed` to `accepted` or `rejected` with `proposed_by <> reviewer` in the same `WHERE`, and the sweep moves an open question to `expired`. A second answer or review finds no row in the state it leaves and is refused.

`session_routes` is insert-only too, one row for each session that started with the router on, written in the transaction that created the session. `project_routers` holds one row a project, which each `PUT` replaces.

A Slack link is never updated. Replacing one deletes the old row and inserts the new one, in one transaction with its audit entry. A link code changes only in `used_at`, from null, and the `UPDATE` that spends it also checks its expiry. A delivery changes only in the columns a lease, an ack, or the end of its link writes, and only while it is `pending`. A delivery is deleted only by `prune_slack_deliveries()`, which takes no argument and deletes every delivery, whatever its status, whose `created_at` is more than 30 days before the database's `now()`. The coordinator calls it on each sweep.

No column defaults to `now()`. Every timestamp comes from the coordinator's injected clock, so tests can move time.

## Roles and grants

| Role | Login | Used by | Privileges |
| --- | --- | --- | --- |
| Database owner (`POSTGRES_USER` in Compose) | yes | `zentri-server migrate up` | Owns every table. Runs migrations. |
| `zentri_app` | no | A group role, created by the migration | `SELECT, INSERT` on `orgs`, `projects`, `users`, `user_profiles`, `audit_log`, `plans`, `session_snapshots`, `session_symbols`, `symbol_doc_embeddings`, `questions`, `answers`, `decisions`, `decision_reviews`, `prd_revisions`, `session_routes`. `UPDATE` on `projects` only for `edits_fail_open` and `context_budget_bytes`, on `users` only for `skill_level`, on `questions` only for `status`, `reminded_at`, `escalated_at`, `closed_at`, and on `decisions` only for `status`, `reminded_at`, `decided_at`. `SELECT, INSERT` on `context_documents`, with `UPDATE` only for `body`, `embedding`, `embedding_model`, `removed_at`, `removed_by`. `SELECT, INSERT` on `session_context_usage`, with `UPDATE` only for `used_bytes`, `unlisted_serves`, `updated_at`, and on `session_context_items`, with `UPDATE` only for `bytes`, `times`, `last_served_at`. `SELECT, INSERT` on `run_pr_reviews`, with `UPDATE` only for `state`. `SELECT, INSERT, UPDATE` on `invites`, `sessions`, `tokens`, `file_claims`, `notices`, `intents`, `intent_thresholds`, `project_routers`. `SELECT, INSERT, DELETE` on `slack_links`. `SELECT, INSERT` on `slack_link_codes` and `slack_deliveries`, with `UPDATE` on `slack_link_codes` only for `used_at`, and on `slack_deliveries` only for `status`, `attempts`, `next_attempt_at`, `leased_until`, `lease_id`, `last_error_type`, `delivered_at`. `SELECT, INSERT` on `claim_rate_buckets`, with `UPDATE` only for `tokens` and `updated_at`. `EXECUTE` on `prune_slack_deliveries()` and `prune_claim_rate_buckets()`, which no other role but their owner may run. No `DELETE` but on `slack_links`, and no `TRUNCATE` or DDL anywhere. |
| `zentri_retention` | no | Owner of `prune_slack_deliveries()` (migration 00012) and `prune_claim_rate_buckets()` (migration 00014), `SECURITY DEFINER` functions with `search_path` pinned to `pg_catalog, pg_temp`. Created by migration 00012 | `USAGE` on schema `public`, `SELECT (created_at)` and `DELETE` on `slack_deliveries`, `SELECT (updated_at)` and `DELETE` on `claim_rate_buckets`, nothing else. `zentri_app` is not a member, so the coordinator deletes these rows only through the functions. |
| `zentri_coordinator` | yes | `zentri-server serve --no-migrate` in Compose | Member of `zentri_app`. Created by `deploy/postgres/init/002-coordinator-role.sh`. |

The coordinator deletes Slack links, and an unlink is in the audit chain. It deletes Slack deliveries only through the 30-day prune, and the prune is not audited, since a delivery is a copy of a notice the coordinator keeps. It deletes claim rate buckets only through the one-hour prune, which is not audited either, since an idle bucket is full and holds nothing a missing row does not. Claims, sessions, and tokens end by setting `released_at`, `ended_at`, or `revoked_at`. A database superuser can still bypass the grants, which is why `zentri-server audit verify` exists.

## Auto-merge settings and budget results

[`00018_automerge.sql`](../../server/migrations/00018_automerge.sql) adds the tables of [ADR-0022](../adr/0022-automerge-eligibility.md). `automerge_settings` has one row per project a lead configured: `enabled`, `budgets` as a JSON array (`automerge_settings_budgets_array`), and who changed it last. No row means the check is off with no budgets. `budget_results` keeps every value CI reported, one row per metric per report, with the integration token that sent it. The head SHA must be a full commit ID (`budget_results_sha_format`), the metric a lower-case name (`budget_results_metric_format`), and the value finite (`budget_results_value_finite`). A verdict reads the worst value per metric for the head commit, through `budget_results_commit_idx`. The coordinator caps a commit at 1000 rows. Nothing prunes either table yet.

## Runner pull requests

[`00020_run_pull_requests.sql`](../../server/migrations/00020_run_pull_requests.sql) adds `run_pull_requests`, the queue of [ADR-0019](../adr/0019-factory-runner.md#d3-as-built) that the GitHub App leases. A run that finishes `done` or `needs_human` with its branch inserts one row, keyed by its session, in the finish transaction. The branch must be a session branch (`run_pull_requests_branch_format`) and the outcome `done` or `needs_human` (`run_pull_requests_outcome_check`). A row is `pending`, `opened`, or `dead` (`run_pull_requests_status_check`). An `opened` row, and only one, has `number`, `url`, and `opened_at` (`run_pull_requests_opened_shape`), with a positive number and an `https` URL. A lease writes `lease_id`, `leased_until`, and `attempts`; an ack clears `leased_until` and writes the status or `next_attempt_at`. Due rows are found through `run_pull_requests_pending_idx`. Migration 00020 gives `zentri_app` `SELECT, INSERT, UPDATE` on it and adds `run_pr_opened` to the notice kinds. Nothing deletes or prunes the table yet.

## Session skill versions

[`00022_session_skills_version.sql`](../../server/migrations/00022_session_skills_version.sql) adds the nullable `sessions.skills_version` of [ADR-0023](../adr/0023-workflow-skills-and-retro.md). It is the version of the skills in the session's kit, as the CLI says at register or queued start, or the runner says at finish. It must be 24 lowercase hex digits (`sessions_skills_version_format`). NULL means the session recorded none: a session from before 00022, a local Codex session, or an agent without a kit. Stats read NULL as `unknown`. The coordinator writes it in the transaction that creates the session or, for a runner session, in the one that ends the run. `zentri_app` already has `UPDATE` on `sessions`, so 00022 grants nothing.

## Retro queue

[`00023_retro.sql`](../../server/migrations/00023_retro.sql) adds the retro loop of [ADR-0023](../adr/0023-workflow-skills-and-retro.md#e2-as-built). `project_dispatch_settings.retro` turns it on for a project, false by default. `intents.retro_of_session_id` names the session a retro intent reviews; `intents_retro_of_session_idx`, unique where it is set, keeps one retro per session. `retro_queue` has one row per queued session, keyed by `session_id`, written in the transaction that finishes a runner session. It holds the outcome (`done` or `needs_human`, `retro_queue_outcome_check`), the signal counts at finish, never their text, and a status of `pending`, `queued` or `skipped` (`retro_queue_status_check`). Only a `queued` row has `intent_id` (`retro_queue_queued_shape`). The coordinator's sweep reads pending rows through `retro_queue_pending_idx`, and the daily cap of 5 counts a project's rows of the last 24 hours through `retro_queue_project_day_idx`, under a per-project advisory lock taken before the audit lock. `reason` says why a row was skipped, in at most 200 characters. Migration 00023 gives `zentri_app` `SELECT, INSERT, UPDATE` on it. Nothing prunes it yet.

## Knowledge base documents

[`00025_context_documents.sql`](../../server/migrations/00025_context_documents.sql) adds the knowledge base of [ADR-0024](../adr/0024-curated-knowledge-base.md). `context_documents` holds the documents people add, one row each, with the project, the author, a title of 1 to 200 characters (`context_documents_title_length`) and a body of at most 64 KiB (`context_documents_body_size`), both after the secret scan. `redacted` is true when the scan replaced anything. `embedding` and `embedding_model` hold one vector of the title and the first 8,192 runes of the body; a row the embedder failed on has neither (`context_documents_embedding_has_model`). A remove sets `removed_at` and `removed_by`, blanks the body and drops the embedding, and keeps the title and author for the audit trail (`context_documents_removed_shape`). Lists and the 1,000-document cap read live rows through `context_documents_project_idx`. The cap is counted under a per-project advisory lock. Migration 00025 gives `zentri_app` `SELECT, INSERT` on it, and `UPDATE` only on `body`, `embedding`, `embedding_model`, `removed_at` and `removed_by`. No role deletes from it.

The same migration adds `embedding` and `embedding_model` to `prd_revisions` (`prd_revisions_embedding_has_model`), written when a revision is saved. Revisions from before 00025 have none. The other knowledge-base sources, decisions and answered questions, are read in place: search is one union query, and nothing is copied.

## Context budget

[`00026_context_budget.sql`](../../server/migrations/00026_context_budget.sql) adds the per-session context budget of [ADR-0024](../adr/0024-curated-knowledge-base.md#f2-as-built). `projects.context_budget_bytes` is how many bytes of knowledge-base results each session of the project may receive, 65,536 by default, from 0 to 1,048,576 (`projects_context_budget_range`). `session_context_usage` holds one row per session that searched, with its org and project, `used_bytes` and `unlisted_serves`. A charge locks that row, so two searches at once cannot spend the same remainder. `session_context_items` holds one row per session, kind and item ID, with the bytes and number of serves summed and the first and last serve. A session lists at most 200 items; serves of new items past that add only to `used_bytes` and `unlisted_serves`. Titles are not copied: a read joins each item to its source in the session's project. The migration gives `zentri_app` `UPDATE` on `projects` for `context_budget_bytes`, `SELECT, INSERT` on both tables, and `UPDATE` only on `used_bytes`, `unlisted_serves`, `updated_at` and on `bytes`, `times`, `last_served_at`. No role deletes from them.

## Factory metrics

[`00027_factory_metrics.sql`](../../server/migrations/00027_factory_metrics.sql) adds what the factory section of `zt stats` reads ([ADR-0025](../adr/0025-factory-metrics.md)).

- `sessions.run_outcome` is the outcome a runner reported at finish: `done`, `failed`, or `needs_human` (`sessions_run_outcome_check`), only on a runner's session (`sessions_run_outcome_runner`). It is `NULL` while the run goes on and for a run the coordinator ended `abandoned`. The migration fills it for earlier runs from each session's latest `run.finish` audit row.
- `run_pull_requests` gains the last GitHub state the App reported: `ready_at`, `closed_at`, `merged_at`, `merge_kind` (`auto`, `human`, or `other`, `run_pull_requests_merge_kind_check`), `auto_merge`, and `github_at`, GitHub's `updated_at` of the state applied, which orders events. `merged_at` and `merge_kind` are set together, and a merge has `closed_at` (`run_pull_requests_merge_shape`). Every GitHub column is `NULL` until `github_at` is set (`run_pull_requests_github_shape`). A merge is final: no later event changes the row. Merges are found through `run_pull_requests_merged_idx`.
- `run_pr_reviews` holds one row per review a person submitted on a run pull request, keyed by GitHub's review ID (positive, `run_pr_reviews_id_positive`), with the session, org, project, `state` (`approved`, `changes_requested`, `commented`, or `dismissed`, `run_pr_reviews_state_check`) and `submitted_at`. A repeat changes nothing, and a dismissal sets `state` to `dismissed`. A pull request keeps at most 200 reviews. No login, title, body or comment is stored.

`zentri_app` already updates `sessions` and `run_pull_requests`. The migration gives it `SELECT, INSERT` on `run_pr_reviews` and `UPDATE` only on `state`. No role deletes from it.

## Intent queued notice

[`00028_intent_queued_notice.sql`](../../server/migrations/00028_intent_queued_notice.sql) adds `intent_queued` to the notice kinds, for the Slack Dispatch button ([ADR-0019](../adr/0019-factory-runner.md#slack-dispatch-as-built)). It changes no table.

## Join requests

[`00029_join_requests.sql`](../../server/migrations/00029_join_requests.sql) adds `join_requests`, what `zt join` asks for and a person decides in a browser ([ADR-0028](../adr/0028-zt-join-and-browser-sign-in.md)). A row holds the hashes of the device code and the user code, never the codes, with the project's name, the computer's name and system as the caller gave them, and the address the coordinator saw. No one has signed in when a row is made, so it has no org and no project key: the org of the person who approves decides which project the name means. `join_requests_decided_check` allows one decision, approved or denied, by a user, and only an approved request is collected (`claimed_at`). The token is made when the terminal collects it, so an approved request that nobody collects leaves none. `poll_seconds` grows when the terminal polls too early.

`prune_join_requests()` deletes requests that expired more than an hour ago, and returns the count. It is built like the other prunes: `zentri_retention` owns it, and `zentri_app` has no `DELETE` on the table. The audit log keeps who approved, denied and collected.

The migration also adds `browser` to the token kinds. A browser token has a user and an expiry, like a user token.

## Symbol doc embeddings

[`00015_symbol_doc_embeddings.sql`](../../server/migrations/00015_symbol_doc_embeddings.sql) adds `symbol_doc_embeddings` and `session_symbols.doc_key`, the doc-text signal of [ADR-0017](../adr/0017-doc-text-near-duplicate-symbols.md). A row is the vector of one doc text under one doc scorer in one project. `model` is `doc-lexical-v1` for the offline scorer, or the embedder's name. `doc_key` is the SHA-256 of the capped text the scorer read (`symbol_doc_embeddings_doc_key_length`). The table holds no text, since `session_symbols.doc` already holds it after the secret scan. A snapshot inserts the vectors it computed with `ON CONFLICT DO NOTHING`, so a text is embedded once per project and model.

`session_symbols.doc_key` names the vector of a symbol's doc (`session_symbols_doc_key_length`). It is null when the doc has fewer than 3 content words, and on every row written before 00015, so those symbols match by name alone. A key can name no vector, when the embedder failed for that snapshot. Matching joins both tables on project, model, and key, so it compares vectors of one model only. Nothing prunes `symbol_doc_embeddings`, as nothing prunes `session_symbols`. Migration 00015 gives `zentri_app` `SELECT, INSERT` on it.

## Claim rate buckets

[`00014_claim_rate_buckets.sql`](../../server/migrations/00014_claim_rate_buckets.sql) adds `claim_rate_buckets`, the claim request limit of [ADR-0005](../adr/0005-coordinator-persistence-claims-audit.md) (amended 2026-12-01). A row is one session's token bucket: the tokens it held at `updated_at`, never below 0 (`claim_rate_buckets_tokens_nonnegative`). A claim request that names a path the session does not hold charges it with one `INSERT ... ON CONFLICT DO UPDATE ... WHERE`, in the claim's transaction. The update refills the bucket at 1 a second up to 60, takes one token, and never moves `updated_at` back. When less than one token is left, the `WHERE` fails, no row comes back, and the request gets 429 `claim_rate_limited`. Every coordinator on the database charges the same row.

`prune_claim_rate_buckets()` deletes every bucket whose `updated_at` is more than an hour before the database's `now()`, and returns the count. A bucket idle for a minute is full, and a full bucket acts like a missing row, so the prune changes no limit. The coordinator calls it on each sweep.

## License

[`00013_license.sql`](../../server/migrations/00013_license.sql) adds `license`, which holds the installed license file of [ADR-0013](../adr/0013-accounts-and-license-keys.md). Its key `id` is always true (`license_singleton`), so it has at most one row, and its `file` is 1 to 16384 bytes (`license_file_size`). Installing a license replaces the row in the transaction that appends its `license.installed` audit entry. The coordinator verifies the stored file again each time it loads it, so a row edited by hand unlocks nothing. Migration 00013 gives `zentri_app` `SELECT, INSERT` on `license` and `UPDATE` only for `file` and `installed_at`, and no `DELETE`.

The accounts Worker that signs these files keeps its own tables in D1, not in this database. [ADR-0013](../adr/0013-accounts-and-license-keys.md#2-data) section 2 lists them, and [`web/accounts/migrations`](../../web/accounts/migrations) creates them. The coordinator never reads them.

## Locks

Writers take locks in one order, so no two transactions wait on each other in a cycle:

1. The intent registration advisory lock, keyed by project (`pg_advisory_xact_lock(0x7a656e74, hash of the project ID)`). Only registration takes it, before any row lock, so registrations in one project run one at a time. The M5 writers take their own advisory lock first in the same place: an ask keyed by session (`0x7a717374`), a proposal keyed by session (`0x7a646563`), and a PRD write keyed by intent (`0x7a707264`). Each holds a per-session or per-intent limit across concurrent requests, and none takes another's lock.
2. The session row. A claim request takes `FOR SHARE`. A status change takes `FOR NO KEY UPDATE`, so it waits for in-flight claim requests and they wait for it.
3. The session's claim rate bucket, when a claim request is charged. The upsert locks the row, so charges for one session queue on it.
4. Claim rows, in byte order of path.
5. The audit advisory lock (`pg_advisory_xact_lock`), always last, so it is held only for the final statements of a transaction.

The Slack writers take no advisory lock and hold no session or claim row. Redeeming a code locks the code row through the `UPDATE` that spends it, then deletes and inserts the user's link. A link holds no row lock, since the app role cannot update it, so two redemptions for one Slack user meet at its unique key. Ending a link updates the user's pending deliveries. A lease takes due deliveries `FOR UPDATE SKIP LOCKED`, and an ack takes its one delivery `FOR UPDATE`. Writing a user notice, in a notice batch or alone, only inserts its delivery. The prune deletes deliveries more than 30 days old in one statement, so it waits only on a lease or an ack of such a delivery. The bucket prune deletes idle buckets in one statement and takes no other lock, so it waits only on a charge of such a bucket.

## Value metrics

`zt stats` and `GET /v1/projects/{id}/stats` read these from rows that already exist, in one snapshot ([`server/internal/stats/stats.go`](../../server/internal/stats/stats.go)). The window is `(since, until]`: `until` is now, `since` is `until` minus `days` days. `days` defaults to 30 and is 1 to 365. Every count is for one project.

| Metric | Counts |
| --- | --- |
| `duplicates_prevented` | Intents created in the window with class `active_duplicate` or `already_done` and resolution `merge`, `queue`, `join_as_watcher`, or `escalate`. A requester who went ahead anyway (`run_anyway` or `fork`) is not counted. This is a floor: a duplicate the pipeline missed is not counted either. |
| `conflicts_avoided` | The sum of `count` over `claim_conflict` notices created in the window with payload `role` = `requester`. A refused claim request makes one such notice for each session that holds one of its paths, so it counts once per holder. The holder's own notice (`role` = `holder`) is not counted. A repeat folded into an unacked notice adds to its `count` and counts in the window of that notice's `created_at`. An edit made without a claim (`unclaimed_edit`) is not counted, since the conflict already happened. |
| `answers_reused` | Answers with source `reuse` created in the window. |
| `time_to_answer` | Over answers with source `human` created in the window: `count`, and the median and 90th percentile (`percentile_cont`) of answer `created_at` minus question `created_at`, in seconds. The median and p90 are absent when `count` is 0. |
| `questions.open`, `questions.answered`, `questions.expired` | Questions created in the window, by their status now. |
| `decisions.pending` | Decisions created in the window and still `proposed`. |
| `decisions.approved`, `decisions.rejected` | Reviews created in the window, by verdict. |
| `decisions.auto_accepted` | Decisions created in the window with risk `low`. They were accepted when proposed. |
| `routing.cheap`, `routing.frontier` | Routes created in the window that gave the session that tier's model. |
| `routing.skipped` | Routes created in the window that gave no model: `subscription`, `no_model`, or `no_prompt`. A session started with the project's router off records no route and is not counted. |
| `retros_opened` | Retro intents (`retro_of_session_id` set) created in the window. |
| `factory` | Runner runs, their outcomes, provider kinds and pull requests, lead times, merges and human review. Each field, its source and its window are in [ADR-0025](../adr/0025-factory-metrics.md). `factory.lead_time.pr_to_merge`, `request_to_merge` and `factory.merges` are `null` until the GitHub App has reported a state for some run pull request of the project, and `factory.human_review` until it has reported a review. |
| `skills[]` | Sessions created in the window, grouped by `skills_version`, with NULL as `unknown`, most sessions first, then by version. For each group: `sessions`, the count; `repeat_questions`, answers with source `reuse` to those sessions' questions; `refused_claims`, the sum of `count` over those sessions' `claim_conflict` notices with payload `role` = `requester`. Answers and notices count whenever they were made, since the group is fixed by when the session started. |
