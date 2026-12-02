# Migrations

Postgres schema migrations, applied by [goose v3](https://github.com/pressly/goose) and embedded in the `zentri-server` binary ([ADR-0005](../../docs/adr/0005-coordinator-persistence-claims-audit.md)).

- `zentri-server migrate up` applies pending migrations. `zentri-server serve` does the same at start unless you pass `--no-migrate`.
- Migrations are forward-only in production. Each file keeps a `Down` section for local development.
- File names are `NNNNN_description.sql`. Never edit a migration that has shipped. Add a new one.
- No column defaults to `now()`. The coordinator passes every timestamp from its `Clock`.
- Every enumeration is a named `CHECK` constraint (`<table>_<column>_check`) that mirrors a Go type in `server/internal/domain`. `TestEnumsMatchMigrations` fails when the two drift.
- Grant the `zentri_app` role exactly what the coordinator needs on each new table. It never gets `DELETE`, and it gets only `SELECT` and `INSERT` on `audit_log`.
- A delete the coordinator needs but should not hold goes through a `SECURITY DEFINER` function, as `prune_slack_deliveries()` in 00012 and `prune_claim_rate_buckets()` in 00014 do. A `NOLOGIN` role that holds only that delete owns the function. Pin its `search_path` to `pg_catalog, pg_temp`, schema-qualify every table in it, revoke `EXECUTE` from `PUBLIC`, and grant it to `zentri_app`. Let the function decide what it deletes, so no argument can widen it. Giving the function to that role needs a migration role that is a superuser or a member of it. The Compose database owner is a superuser.

The schema is drawn in [docs/architecture/schema.md](../../docs/architecture/schema.md).
