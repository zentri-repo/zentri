<!-- SPDX-License-Identifier: Apache-2.0 -->

# Coordinator schema

The coordinator's Postgres schema as of M3. The source of truth is the migrations: [`00001_coordinator_core.sql`](../../server/migrations/00001_coordinator_core.sql), [`00002_intents.sql`](../../server/migrations/00002_intents.sql), [`00003_judge_cosine.sql`](../../server/migrations/00003_judge_cosine.sql), [`00004_mcp_notices.sql`](../../server/migrations/00004_mcp_notices.sql), and [`00005_plans_snapshots.sql`](../../server/migrations/00005_plans_snapshots.sql). The design is in [ADR-0005](../adr/0005-coordinator-persistence-claims-audit.md), [ADR-0006](../adr/0006-intent-pipeline.md), and [ADR-0007](../adr/0007-mcp-and-agent-adapters.md).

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
    }
    tokens {
        uuid id PK
        uuid org_id FK
        text kind "user, session, admin, integration"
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
        timestamptz created_at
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

`plans`, `session_snapshots`, and `session_symbols` are insert-only. The newest row by `(created_at, id)` is a session's current plan or snapshot, and a symbol belongs to the snapshot that listed it.

No column defaults to `now()`. Every timestamp comes from the coordinator's injected clock, so tests can move time.

## Roles and grants

| Role | Login | Used by | Privileges |
| --- | --- | --- | --- |
| Database owner (`POSTGRES_USER` in Compose) | yes | `zentri-server migrate up` | Owns every table. Runs migrations. |
| `zentri_app` | no | A group role, created by the migration | `SELECT, INSERT` on `orgs`, `projects`, `users`, `user_profiles`, `audit_log`, `plans`, `session_snapshots`, `session_symbols`. `UPDATE` on `projects` only for `edits_fail_open`. `SELECT, INSERT, UPDATE` on `invites`, `sessions`, `tokens`, `file_claims`, `notices`, `intents`, `intent_thresholds`. No `DELETE`, `TRUNCATE`, or DDL anywhere. |
| `zentri_coordinator` | yes | `zentri-server serve --no-migrate` in Compose | Member of `zentri_app`. Created by `deploy/postgres/init/002-coordinator-role.sh`. |

The coordinator never deletes rows. Claims, sessions, and tokens end by setting `released_at`, `ended_at`, or `revoked_at`. A database superuser can still bypass the grants, which is why `zentri-server audit verify` exists.

## Locks

Writers take locks in one order, so no two transactions wait on each other in a cycle:

1. The intent registration advisory lock, keyed by project (`pg_advisory_xact_lock(0x7a656e74, hash of the project ID)`). Only registration takes it, before any row lock, so registrations in one project run one at a time.
2. The session row. A claim request takes `FOR SHARE`. A status change takes `FOR NO KEY UPDATE`, so it waits for in-flight claim requests and they wait for it.
3. Claim rows, in byte order of path.
4. The audit advisory lock (`pg_advisory_xact_lock`), always last, so it is held only for the final statements of a transaction.
