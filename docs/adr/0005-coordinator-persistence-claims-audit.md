# 0005. Coordinator persistence, file claims, and audit chain

- Status: Accepted
- Date: 2026-11-24

## Context

M1 builds the coordinator core: schema, auth, sessions, file claims, and the audit log. Three choices shape every later milestone:

- how the schema is versioned and queried,
- how the database guarantees one active write claim per path while claims also expire,
- how the audit log stays tamper-evident when many requests write at once.

## Decision

### Schema and queries

1. Migrations use **goose v3**. SQL files live in `server/migrations/` and are embedded in the binary with `embed.FS`. `zentri-server migrate up` applies them, and `zentri-server serve` applies them at start unless `--no-migrate` is set. Migrations are forward-only in production. Each file still has a `Down` section for development.
2. Queries are hand-written SQL through **pgx v5**, in `server/internal/store`. No ORM and no code generator. Each subsystem package owns its queries and receives a `*pgxpool.Pool`.
3. Primary keys are UUIDv7 (`github.com/google/uuid`), generated in Go, so IDs sort by creation time. Timestamps are `timestamptz`.
4. **Time comes from Go, not from `now()` in SQL.** Every query that compares against the current time takes it as a parameter from an injected `Clock`. Tests advance a fake clock to test TTL expiry without sleeping.
5. Enumerations (`role`, `session_status`, `claim_mode`, `notice_kind`) are Postgres `CHECK` constraints that mirror Go string types. A Go test asserts that the two lists match.

### File claims

1. A claim row has `project_id`, `session_id`, `path`, `mode` (`write` only in v1), `acquired_at`, `expires_at`, `released_at`, and `release_reason` (`explicit`, `session_end`, `expired`, `waiting_human`).
2. A partial unique index on `(project_id, path) WHERE released_at IS NULL` enforces one active claim per path. The database enforces this rule, not application code.
3. Claiming paths for a session runs in one transaction:
   1. Mark rows for the requested paths whose `expires_at` has passed as released, with reason `expired`.
   2. `INSERT ... ON CONFLICT (project_id, path) WHERE released_at IS NULL DO NOTHING` for each path.
   3. When the conflicting row belongs to the same session, extend its `expires_at` (an idempotent re-claim).
   4. For each path that conflicts with another session, return the holder: session ID, owner user, intent ID, and `acquired_at`.

   Paths are processed in sorted order, so two sessions that claim overlapping sets cannot deadlock.
4. A claim request is **partial-grant**: each path is granted or denied on its own. The caller sees both lists. A denial writes a `claim_conflict` notice to both sessions.
5. The default TTL is 30 minutes. A session heartbeat extends every active claim of that session. `zt done`, session end, and `waiting_human` release them.
6. A session may hold at most 500 active claims, and may make at most 60 claim requests per minute (threat T6). [ADR-0007](0007-mcp-and-agent-adapters.md) amends this. A request for paths the session already holds is a renewal and does not count toward the 60.
7. **Paths are normalized by `pkg/paths`, shared by the CLI and the server.** The client resolves symlinks against its worktree, because only the client sees the filesystem. The shared function then:
   - converts separators to `/` and applies Unicode NFC,
   - cleans `.` and `./` segments,
   - rejects absolute paths, any path that escapes the root, empty paths, and NUL bytes,
   - folds case when the project sets `case_insensitive_paths`.

   The server normalizes again and never trusts the client's normalization. A rename claims both the old path and the new path.

### Sessions

Session status is a state machine defined as a table in Go:

| From | Allowed next states |
| --- | --- |
| `starting` | `running`, `failed`, `abandoned` |
| `running` | `waiting_human`, `idle`, `done`, `failed`, `abandoned` |
| `waiting_human` | `running`, `done`, `failed`, `abandoned` |
| `idle` | `running`, `done`, `failed`, `abandoned` |
| `done`, `failed`, `abandoned` | none (terminal) |

A background sweeper marks a session `abandoned` when its last heartbeat is older than 10 minutes. [ADR-0007](0007-mcp-and-agent-adapters.md) amends this. Staleness counts from the later of the last heartbeat and the coordinator's start time. Entering a terminal state releases its claims and revokes its session token in the same transaction.

### Audit log

1. `audit_log` is append-only. The coordinator's database role has `INSERT` and `SELECT` on it, but not `UPDATE` or `DELETE`. The table grants and the docs say so, though a database superuser can still bypass them.
2. Each row stores `prev_hash` and `hash = SHA-256(prev_hash ‖ canonical_json(row without hash))`. Canonical JSON has sorted keys and RFC 3339 UTC timestamps in nanoseconds.
3. Appends serialize on `pg_advisory_xact_lock(<audit lock key>)` inside the transaction that makes the change. The audit row commits or rolls back together with the change it records.
4. `zentri-server audit verify` walks the chain and reports the first broken row.

### API contract and telemetry

1. The OpenAPI 3.1 spec is hand-written at `server/internal/api/openapi.yaml`. A Go test loads it, validates it, and checks that every route the router registers appears in the spec, and the reverse.
2. `/metrics` serves Prometheus metrics with `client_golang`. OpenTelemetry tracing turns on only when `OTEL_EXPORTER_OTLP_ENDPOINT` is set.

### Database roles

1. Migrations run as the database owner. The coordinator serves as a login role that is a member of `zentri_app`, a `NOLOGIN` group role the first migration creates.
2. `zentri_app` has `SELECT` and `INSERT` on `orgs`, `projects`, `users`, `user_profiles`, and `audit_log`, and `SELECT`, `INSERT`, and `UPDATE` on `invites`, `sessions`, `tokens`, `file_claims`, and `notices`. It has no `DELETE`, `TRUNCATE`, or DDL on any table. Claims, sessions, and tokens end by setting a timestamp, never by deleting a row.
3. Compose runs a one-shot `migrate` service as the owner, then `serve --no-migrate` as `zentri_coordinator`. `serve` without `--no-migrate` reads `ZENTRI_MIGRATE_DATABASE_URL` for the owner connection and falls back to `ZENTRI_DATABASE_URL`.

## Implementation notes (M1)

These record choices made while building M1 that the decision above leaves open.

1. **Lock order.** A transaction locks the session row first, then claim rows in byte order of path, then the audit advisory lock. A claim request locks the session `FOR SHARE`. A status change locks it `FOR NO KEY UPDATE`, which conflicts with `FOR SHARE`, so a session cannot end while one of its claim requests is in flight. `NO KEY UPDATE` rather than `UPDATE` keeps inserts that reference the session from blocking. (Amended 2026-12-01, below: a claim request that is charged locks its session's rate bucket after the session row and before claim rows.)
2. **Claim rate limit.** The 60 claim requests per minute per session are counted in memory, per coordinator process. A restart resets the count. One coordinator per database is the v0.1 deployment. Since ADR-0007, a renewal is not counted. (Amended 2026-12-01, below: the count is in Postgres.)
3. **Truncation from the tail.** The chain detects edits, inserts, and deletions in the middle, but removing the newest rows leaves a valid shorter chain. `audit verify` prints the head hash so an operator can record it elsewhere and compare later.
4. **Readiness.** `store.Open` pings Postgres, so `serve`, `migrate up`, and `audit verify` fail at start when the database is unreachable.
5. **Bootstrap admin.** ADR-0003 reads the first admin token from `ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE`. When that variable is unset, `serve` generates a token and prints it once to stdout, outside the structured log, while no admin exists. It is never printed again, and the log redaction pattern covers every other line.
6. **User token rights.** A user token records `role:<role>` as its scope when it is issued, but each request uses the user's current role from `users`. Demoting a user takes effect on the next request.
7. **Integration tokens.** ADR-0003 gives no lifetime. They expire after 365 days and carry exactly one of their fixed scopes.
8. **Authorization errors.** A denied request for a resource in another org returns 404, so IDs cannot be probed across orgs. A denied request in the caller's own org returns 403. A handler that returns without calling `authorize()` answers 500, never success.
9. **Rate limits.** Per-token buckets apply after the token authenticates. Failed authentication counts against the client IP's anonymous bucket. The IP is the TCP peer. Forwarded headers are not trusted, because v0.1 expects no proxy in front of the coordinator.
10. **Metrics.** `/metrics` needs no token, like `/healthz` and `/readyz`. Compose publishes the port on `127.0.0.1` only. Labels use the route pattern, never the raw path. (Amended by ADR-0008: beyond loopback `/metrics` needs an admin or `metrics:read` token.)

## Amended 2026-12-01 (M8 slice C)

Implementation note 2 no longer holds. The claim rate limit is counted in Postgres, so several coordinators on one database enforce one limit per session.

1. **Bucket.** Migration 00014 adds `claim_rate_buckets`, one row per session: the tokens it held at `updated_at`. The limit is unchanged, a burst of 60 refilled at 1 a second. A request that names a path the session does not hold charges one token. A pure renewal charges nothing, as ADR-0007 decided.
2. **Charge.** One `INSERT ... ON CONFLICT DO UPDATE ... WHERE` refills the bucket by the elapsed time, takes a token when one is there, and returns no row when none is. The upsert locks the session's row, so concurrent requests from any coordinator queue on it, and each sees what the last one left. It runs in the claim's transaction, so a request that rolls back or is retried pays once at most. A refused request gets the same 429 `claim_rate_limited` as before.
3. **Clocks.** `updated_at` comes from the coordinator's clock, like every other timestamp. Elapsed time is never negative and `updated_at` never moves back, so a coordinator whose clock lags refills nothing until it passes the bucket's time. Skew makes the limit stricter, never looser.
4. **Lock order.** Session row, then the session's rate bucket when the request is charged, then claim rows in byte order of path, then the audit lock. A pure renewal never touches the bucket, and the prune locks only bucket rows and takes no other lock, so no cycle forms.
5. **Cleanup.** A bucket idle for a minute is full, and a full bucket acts like a missing row. The sweep calls `prune_claim_rate_buckets()`, which deletes rows idle for an hour by the database's clock. The hour leaves room for skew between the coordinators and Postgres. A coordinator whose clock runs more than an hour behind the database could see its bucket pruned early and get one extra burst. `zentri_app` still holds no `DELETE`. As in 00012, the function is `SECURITY DEFINER`, owned by the `NOLOGIN` role `zentri_retention`, takes no argument, pins `search_path`, and only `zentri_app` may run it.
6. **Rejected.** Advisory locks with a count in memory would not survive a restart. A row per request with a count over the last minute grows with traffic and needs a range scan under a lock. Redis would add a service to a self-hosted install. The per-token, per-IP, note, plan, and snapshot limits stay in memory (ADR-0003, threat model Deferred list).

## Pinned dependencies

M1 shipped with `go 1.25.7` and held five modules one release behind, because their newest releases declare `go 1.26.0`. The owner approved Go 1.26 on 2026-11-24, and M2 raised `go.mod` to `go 1.26.0`. Every direct dependency is now on its newest release. The versions were checked against `proxy.golang.org` on 2026-11-24.

| Module | Version | Held at in M1 |
| --- | --- | --- |
| `github.com/pressly/goose/v3` | v3.30.1 | v3.27.3 |
| `github.com/jackc/pgx/v5` | v5.13.0 | v5.13.0 |
| `github.com/google/uuid` | v1.6.0 | v1.6.0 |
| `github.com/prometheus/client_golang` | v1.25.0 | v1.24.1 |
| `go.opentelemetry.io/otel`, `otel/sdk`, `otel/trace`, `otel/exporters/otlp/otlptrace/otlptracehttp` | v1.47.0 | v1.46.0 |
| `go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp` | v0.72.0 | v0.71.0 |
| `github.com/getkin/kin-openapi` (tests only) | v0.153.0 | v0.153.0 |
| `github.com/spf13/cobra` | v1.10.2 | v1.10.2 |
| `golang.org/x/text` | v0.44.0 | v0.41.0 |
| `golang.org/x/time` | v0.16.0 | v0.15.0 |

Toolchains follow one rule. Tests, builds, lint, and the server image (`golang:1.26`) use the floor in `go.mod`. Only the release workflow runs Go 1.27, because GoReleaser v2.20.3 itself needs Go 1.27.4.

## Consequences

- Claim correctness rests on one index. A bug in application code cannot create two active claims on one path.
- Audit appends serialize. This is fine at self-hosted volumes (hundreds of writes per second). A sharded chain would be needed beyond that.
- Hand-written SQL needs integration tests against real Postgres, which ADR-0001 already requires.
- Tests cover TTL behavior through the fake clock, so they stay fast and deterministic.

## Alternatives considered

- **`golang-migrate`.** It works, but goose supports Go migrations for later data backfills and embeds cleanly.
- **sqlc.** Rejected for now. It adds a generator step and a config file for a few dozen queries.
- **Advisory locks per path instead of a unique index.** Rejected. Locks guard only callers that remember to take them. The index guards every writer.
- **All-or-nothing claim requests.** Rejected. An agent that edits three files should learn which one is blocked and keep the other two.
- **Redis for claims.** Rejected. It is one more service to run, and claims need to join with sessions and the audit log.
