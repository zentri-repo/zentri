-- SPDX-License-Identifier: Apache-2.0
--
-- M2 intent pipeline. Design: docs/adr/0006-intent-pipeline.md
--
-- The rules in 00001 hold here too: UUIDv7 keys from Go, no now() defaults,
-- named CHECK enums mirrored in server/internal/domain, and no DELETE for
-- zentri_app.

-- +goose Up

-- Compose's init script and the test harness create it already. This keeps a
-- bare Postgres working when the migrating role may create extensions.
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE intents (
  id                uuid PRIMARY KEY,
  project_id        uuid NOT NULL REFERENCES projects (id),
  user_id           uuid NOT NULL REFERENCES users (id),
  status            text NOT NULL,
  class             text NOT NULL,
  resolution        text,
  matched_intent_id uuid REFERENCES intents (id),
  fork_of           uuid REFERENCES intents (id),
  ticket_ref        text,
  touched_areas     text[] NOT NULL,
  normalized_text   text NOT NULL,
  summary           text,
  embedding         vector(768),
  embedding_model   text,
  raw_prompt        bytea,
  extractor         text NOT NULL,
  degraded_steps    text[] NOT NULL,
  created_at        timestamptz NOT NULL,
  ended_at          timestamptz,
  CONSTRAINT intents_status_check CHECK (status IN ('active', 'queued', 'done', 'abandoned', 'merged', 'watching', 'escalated')),
  CONSTRAINT intents_class_check CHECK (class IN ('new', 'active_duplicate', 'already_done', 'partial_overlap')),
  CONSTRAINT intents_resolution_check CHECK (resolution IN ('merge', 'queue', 'run_anyway', 'fork', 'join_as_watcher', 'escalate')),
  CONSTRAINT intents_ended_at_terminal CHECK ((ended_at IS NOT NULL) = (status IN ('done', 'abandoned', 'merged'))),
  CONSTRAINT intents_embedding_has_model CHECK (embedding IS NULL OR embedding_model IS NOT NULL),
  CONSTRAINT intents_fork_not_self CHECK (fork_of IS NULL OR fork_of <> id)
);

-- Approximate nearest neighbours. Queries filter by project, model, and
-- status, so they turn on hnsw.iterative_scan to keep filtered results full.
CREATE INDEX intents_embedding_idx ON intents USING hnsw (embedding vector_cosine_ops);
CREATE INDEX intents_project_status_idx ON intents (project_id, status, created_at);
CREATE INDEX intents_project_ticket_idx ON intents (project_id, ticket_ref) WHERE ticket_ref IS NOT NULL;
CREATE INDEX intents_fork_of_idx ON intents (fork_of) WHERE fork_of IS NOT NULL;
CREATE INDEX intents_unembedded_idx ON intents (created_at) WHERE embedding IS NULL;

-- Per-project overrides. A NULL column means the built-in default applies.
CREATE TABLE intent_thresholds (
  project_id       uuid PRIMARY KEY REFERENCES projects (id),
  duplicate_cosine double precision,
  partial_cosine   double precision,
  area_jaccard     double precision,
  dedup_window_ms  integer,
  dedup_cosine     double precision,
  ticket_patterns  text[],
  updated_at       timestamptz NOT NULL
);

-- 00001 left sessions.intent_id without a foreign key until this table existed.
ALTER TABLE sessions ADD CONSTRAINT sessions_intent_fk FOREIGN KEY (intent_id) REFERENCES intents (id);
CREATE INDEX sessions_intent_idx ON sessions (intent_id) WHERE intent_id IS NOT NULL;

-- Notices now go to a session or to a user, never both.
ALTER TABLE notices ALTER COLUMN session_id DROP NOT NULL;
ALTER TABLE notices ADD COLUMN user_id uuid REFERENCES users (id);
ALTER TABLE notices ADD CONSTRAINT notices_one_recipient CHECK (num_nonnulls(session_id, user_id) = 1);
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher'));
CREATE INDEX notices_user_unacked_idx ON notices (user_id, created_at) WHERE acked_at IS NULL AND user_id IS NOT NULL;

GRANT SELECT, INSERT, UPDATE ON intents, intent_thresholds TO zentri_app;

-- +goose Down

DELETE FROM notices WHERE user_id IS NOT NULL OR kind <> 'claim_conflict';
DROP INDEX notices_user_unacked_idx;
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind = 'claim_conflict');
ALTER TABLE notices DROP CONSTRAINT notices_one_recipient;
ALTER TABLE notices DROP COLUMN user_id;
ALTER TABLE notices ALTER COLUMN session_id SET NOT NULL;
DROP INDEX sessions_intent_idx;
ALTER TABLE sessions DROP CONSTRAINT sessions_intent_fk;
UPDATE sessions SET intent_id = NULL;
DROP TABLE intent_thresholds;
DROP TABLE intents;
