-- SPDX-License-Identifier: Apache-2.0
--
-- M1 coordinator core. Design: docs/adr/0005-coordinator-persistence-claims-audit.md
--
-- Rules for every table here:
--   * Primary keys are UUIDv7 generated in Go.
--   * No column defaults to now(). Time comes from the coordinator's Clock.
--   * Enumerations are named CHECK constraints that mirror Go string types in
--     server/internal/domain. A Go test compares the two lists.
--   * The coordinator connects as a member of zentri_app, which never gets
--     DELETE, and gets only SELECT and INSERT on audit_log.

-- +goose Up

-- zentri_app is cluster-wide, so another database may have created it already.
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'zentri_app') THEN
    CREATE ROLE zentri_app NOLOGIN;
  END IF;
EXCEPTION WHEN duplicate_object OR unique_violation THEN
  -- Another migration created it between the check and the CREATE.
  NULL;
END
$$;
-- +goose StatementEnd

CREATE TABLE orgs (
  id         uuid PRIMARY KEY,
  name       text NOT NULL UNIQUE,
  created_at timestamptz NOT NULL
);

CREATE TABLE projects (
  id                     uuid PRIMARY KEY,
  org_id                 uuid NOT NULL REFERENCES orgs (id),
  name                   text NOT NULL,
  case_insensitive_paths boolean NOT NULL,
  created_at             timestamptz NOT NULL,
  CONSTRAINT projects_name_unique UNIQUE (org_id, name),
  CONSTRAINT projects_name_format CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}$')
);

CREATE TABLE users (
  id         uuid PRIMARY KEY,
  org_id     uuid NOT NULL REFERENCES orgs (id),
  handle     text NOT NULL,
  role       text NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT users_handle_unique UNIQUE (org_id, handle),
  CONSTRAINT users_handle_format CHECK (handle ~ '^[a-z0-9][a-z0-9._-]{0,62}$'),
  CONSTRAINT users_role_check CHECK (role IN ('viewer', 'requester', 'engineer', 'lead', 'admin'))
);

CREATE TABLE user_profiles (
  user_id      uuid PRIMARY KEY REFERENCES users (id),
  display_name text NOT NULL,
  email        text,
  updated_at   timestamptz NOT NULL
);

CREATE TABLE invites (
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL REFERENCES users (id),
  code_hash   bytea NOT NULL UNIQUE,
  created_by  uuid NOT NULL REFERENCES users (id),
  created_at  timestamptz NOT NULL,
  expires_at  timestamptz NOT NULL,
  redeemed_at timestamptz,
  CONSTRAINT invites_code_hash_length CHECK (octet_length(code_hash) = 32)
);

CREATE TABLE sessions (
  id                uuid PRIMARY KEY,
  project_id        uuid NOT NULL REFERENCES projects (id),
  user_id           uuid NOT NULL REFERENCES users (id),
  -- Set from M2, when intents exist. The foreign key lands with that table.
  intent_id         uuid,
  status            text NOT NULL,
  created_at        timestamptz NOT NULL,
  last_heartbeat_at timestamptz NOT NULL,
  ended_at          timestamptz,
  CONSTRAINT sessions_status_check CHECK (status IN ('starting', 'running', 'waiting_human', 'idle', 'done', 'failed', 'abandoned')),
  CONSTRAINT sessions_ended_at_terminal CHECK ((ended_at IS NOT NULL) = (status IN ('done', 'failed', 'abandoned')))
);
CREATE INDEX sessions_project_idx ON sessions (project_id, created_at);
CREATE INDEX sessions_live_heartbeat_idx ON sessions (last_heartbeat_at) WHERE ended_at IS NULL;

CREATE TABLE tokens (
  id             uuid PRIMARY KEY,
  org_id         uuid NOT NULL REFERENCES orgs (id),
  kind           text NOT NULL,
  hash           bytea NOT NULL UNIQUE,
  display_prefix text NOT NULL,
  label          text NOT NULL,
  user_id        uuid REFERENCES users (id),
  session_id     uuid REFERENCES sessions (id),
  project_id     uuid REFERENCES projects (id),
  scopes         text[] NOT NULL,
  created_at     timestamptz NOT NULL,
  expires_at     timestamptz,
  last_used_at   timestamptz,
  revoked_at     timestamptz,
  CONSTRAINT tokens_kind_check CHECK (kind IN ('user', 'session', 'admin', 'integration')),
  CONSTRAINT tokens_hash_length CHECK (octet_length(hash) = 32),
  CONSTRAINT tokens_owner CHECK ((kind = 'integration') = (user_id IS NULL)),
  CONSTRAINT tokens_session_binding CHECK (
    CASE WHEN kind = 'session' THEN session_id IS NOT NULL AND project_id IS NOT NULL
         ELSE session_id IS NULL AND project_id IS NULL END),
  -- Admin tokens do not expire, so the bootstrap admin cannot lock itself out.
  CONSTRAINT tokens_expiry CHECK (kind = 'admin' OR expires_at IS NOT NULL)
);
CREATE INDEX tokens_session_idx ON tokens (session_id) WHERE session_id IS NOT NULL;
CREATE INDEX tokens_user_idx ON tokens (user_id, created_at) WHERE user_id IS NOT NULL;

CREATE TABLE file_claims (
  id             uuid PRIMARY KEY,
  project_id     uuid NOT NULL REFERENCES projects (id),
  session_id     uuid NOT NULL REFERENCES sessions (id),
  path           text NOT NULL,
  mode           text NOT NULL,
  acquired_at    timestamptz NOT NULL,
  expires_at     timestamptz NOT NULL,
  released_at    timestamptz,
  release_reason text,
  CONSTRAINT file_claims_mode_check CHECK (mode IN ('write')),
  CONSTRAINT file_claims_release_reason_check CHECK (release_reason IN ('explicit', 'session_end', 'expired', 'waiting_human')),
  CONSTRAINT file_claims_released_with_reason CHECK ((released_at IS NULL) = (release_reason IS NULL))
);
-- The one rule claims rest on: at most one active claim per path in a project.
CREATE UNIQUE INDEX file_claims_one_active_idx ON file_claims (project_id, path) WHERE released_at IS NULL;
CREATE INDEX file_claims_session_active_idx ON file_claims (session_id, path) WHERE released_at IS NULL;
CREATE INDEX file_claims_expiry_idx ON file_claims (expires_at) WHERE released_at IS NULL;

CREATE TABLE notices (
  id         uuid PRIMARY KEY,
  session_id uuid NOT NULL REFERENCES sessions (id),
  kind       text NOT NULL,
  payload    jsonb NOT NULL,
  created_at timestamptz NOT NULL,
  acked_at   timestamptz,
  CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict'))
);
CREATE INDEX notices_unacked_idx ON notices (session_id, created_at) WHERE acked_at IS NULL;

-- Append-only and hash-chained. Rows have no foreign keys, so they outlive
-- what they describe.
CREATE TABLE audit_log (
  seq         bigint PRIMARY KEY,
  at          timestamptz NOT NULL,
  actor_kind  text NOT NULL,
  actor_id    uuid,
  action      text NOT NULL,
  project_id  uuid,
  target_kind text NOT NULL,
  target_id   text NOT NULL,
  detail      jsonb NOT NULL,
  prev_hash   bytea NOT NULL,
  hash        bytea NOT NULL,
  CONSTRAINT audit_log_seq_positive CHECK (seq > 0),
  CONSTRAINT audit_log_hash_length CHECK (octet_length(hash) = 32 AND octet_length(prev_hash) = 32),
  CONSTRAINT audit_log_actor_kind_check CHECK (actor_kind IN ('user', 'session', 'admin', 'integration', 'system'))
);

GRANT USAGE ON SCHEMA public TO zentri_app;
GRANT SELECT, INSERT ON orgs, projects, users, user_profiles, audit_log TO zentri_app;
GRANT SELECT, INSERT, UPDATE ON invites, sessions, tokens, file_claims, notices TO zentri_app;

-- +goose Down
-- Development only. Production migrations are forward-only. The zentri_app
-- role is left in place because other databases in the cluster may use it.
DROP TABLE audit_log;
DROP TABLE notices;
DROP TABLE file_claims;
DROP TABLE tokens;
DROP TABLE sessions;
DROP TABLE invites;
DROP TABLE user_profiles;
DROP TABLE users;
DROP TABLE projects;
DROP TABLE orgs;
