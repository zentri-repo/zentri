-- SPDX-License-Identifier: Apache-2.0
--
-- M3 plans and session diffs. Design: docs/adr/0007-mcp-and-agent-adapters.md
--
-- The rules in 00001 hold here too: no now() defaults, named CHECK enums
-- mirrored in server/internal/domain, and no DELETE for zentri_app. The
-- three new tables are insert-only, so zentri_app gets no UPDATE on them.

-- +goose Up

-- Compose's init script and the test harness create it already. This keeps a
-- bare Postgres working when the migrating role may create extensions.
CREATE EXTENSION IF NOT EXISTS pg_trgm;

ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked'));

-- What a session says it will do. The newest row per session is its current
-- plan. A files entry ending in "/" is a directory prefix. symbols holds
-- [{kind, name, normalized}]. The summary embedding matches plans of other
-- sessions only when embedding_model is the same.
CREATE TABLE plans (
  id              uuid PRIMARY KEY,
  session_id      uuid NOT NULL REFERENCES sessions (id),
  project_id      uuid NOT NULL REFERENCES projects (id),
  summary         text NOT NULL,
  steps           jsonb NOT NULL,
  files           text[] NOT NULL,
  symbols         jsonb NOT NULL,
  embedding       vector(768),
  embedding_model text,
  redacted        boolean NOT NULL,
  created_at      timestamptz NOT NULL,
  CONSTRAINT plans_steps_array CHECK (jsonb_typeof(steps) = 'array'),
  CONSTRAINT plans_symbols_array CHECK (jsonb_typeof(symbols) = 'array'),
  CONSTRAINT plans_embedding_has_model CHECK (embedding IS NULL OR embedding_model IS NOT NULL)
);
CREATE INDEX plans_session_current_idx ON plans (session_id, created_at DESC, id DESC);

-- A session's uncommitted and committed work against its base commit, sent
-- whole on every commit. The newest row per session is its diff. paths are
-- the numstat paths, for note routing. patch is stored after redaction.
CREATE TABLE session_snapshots (
  id              uuid PRIMARY KEY,
  session_id      uuid NOT NULL REFERENCES sessions (id),
  project_id      uuid NOT NULL REFERENCES projects (id),
  base_commit     text NOT NULL,
  numstat         jsonb NOT NULL,
  paths           text[] NOT NULL,
  patch           text NOT NULL,
  patch_truncated boolean NOT NULL,
  redacted        boolean NOT NULL,
  created_at      timestamptz NOT NULL,
  CONSTRAINT session_snapshots_base_commit_hex CHECK (base_commit ~ '^[0-9a-f]{40}$' OR base_commit ~ '^[0-9a-f]{64}$'),
  CONSTRAINT session_snapshots_numstat_array CHECK (jsonb_typeof(numstat) = 'array')
);
CREATE INDEX session_snapshots_session_latest_idx ON session_snapshots (session_id, created_at DESC, id DESC);

-- The public symbols a snapshot adds or changes. Overlap matching looks up
-- normalized by trigram similarity, so it has a trigram index.
CREATE TABLE session_symbols (
  id          uuid PRIMARY KEY,
  snapshot_id uuid NOT NULL REFERENCES session_snapshots (id),
  session_id  uuid NOT NULL REFERENCES sessions (id),
  project_id  uuid NOT NULL REFERENCES projects (id),
  kind        text NOT NULL,
  name        text NOT NULL,
  normalized  text NOT NULL,
  path        text NOT NULL,
  lang        text NOT NULL,
  signature   text NOT NULL,
  doc         text NOT NULL,
  created_at  timestamptz NOT NULL,
  CONSTRAINT session_symbols_kind_check CHECK (kind IN ('func', 'type', 'component', 'route', 'table', 'migration'))
);
CREATE INDEX session_symbols_snapshot_idx ON session_symbols (snapshot_id);
CREATE INDEX session_symbols_normalized_trgm_idx ON session_symbols USING gin (normalized gin_trgm_ops);

-- When an intent ends, the queued intents waiting on it get a notice.
CREATE INDEX intents_matched_queued_idx ON intents (matched_intent_id) WHERE status = 'queued';

GRANT SELECT, INSERT ON plans, session_snapshots, session_symbols TO zentri_app;

-- +goose Down
-- Development only. pg_trgm stays installed, because other databases in the
-- cluster may use it.

REVOKE ALL ON plans, session_snapshots, session_symbols FROM zentri_app;
DROP INDEX intents_matched_queued_idx;
DROP TABLE session_symbols;
DROP TABLE session_snapshots;
DROP TABLE plans;
DELETE FROM notices WHERE kind IN ('overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked');
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note'));
