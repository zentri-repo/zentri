-- SPDX-License-Identifier: Apache-2.0
--
-- M9 slice D: the factory runner.
-- Design: docs/adr/0019-factory-runner.md
--
-- A runner is a process on a team's host that leases dispatched intents
-- and runs them in OpenShell. Zentri stores provider names only: the
-- runner reports the names on its gateway, a user maps their own per
-- agent, and a lead may name a project's service provider. The values stay
-- on the gateway.
--
-- intents.dispatch moves none -> approved -> leased -> started, each step a
-- guarded UPDATE, so two runners never take one intent.

-- +goose Up

CREATE TABLE runners (
  id           uuid PRIMARY KEY,
  org_id       uuid NOT NULL REFERENCES orgs (id),
  name         text NOT NULL,
  -- The agent kinds the runner can run, and the provider names its
  -- gateway reports. Names only, never values.
  agents       text[] NOT NULL,
  providers    text[] NOT NULL,
  created_by   uuid NOT NULL REFERENCES users (id),
  created_at   timestamptz NOT NULL,
  last_seen_at timestamptz,
  -- A retired runner keeps its row for the audit trail; its token is
  -- revoked and it serves no project.
  retired_at   timestamptz,
  CONSTRAINT runners_name_unique UNIQUE (org_id, name),
  CONSTRAINT runners_name_format CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
  CONSTRAINT runners_agents_known CHECK (agents <@ ARRAY['claude', 'codex', 'opencode']::text[] AND cardinality(agents) > 0),
  CONSTRAINT runners_providers_bounded CHECK (cardinality(providers) <= 64)
);

CREATE TABLE runner_projects (
  runner_id  uuid NOT NULL REFERENCES runners (id),
  project_id uuid NOT NULL REFERENCES projects (id),
  PRIMARY KEY (runner_id, project_id)
);
CREATE INDEX runner_projects_project_idx ON runner_projects (project_id);

-- A user's own provider for an agent on a runner.
CREATE TABLE runner_user_providers (
  user_id       uuid NOT NULL REFERENCES users (id),
  runner_id     uuid NOT NULL REFERENCES runners (id),
  agent         text NOT NULL,
  provider_name text NOT NULL,
  updated_at    timestamptz NOT NULL,
  PRIMARY KEY (user_id, runner_id, agent),
  CONSTRAINT runner_user_providers_agent_check CHECK (agent IN ('claude', 'codex', 'opencode'))
);

-- One row per project a lead configured for runners. No row: no git
-- provider, no service provider, no auto-dispatch.
CREATE TABLE project_dispatch_settings (
  project_id         uuid PRIMARY KEY REFERENCES projects (id),
  git_provider       text,
  -- {"claude": "team-anthropic", ...}. Empty means no service provider.
  service_providers  jsonb NOT NULL,
  service_daily_cap  integer,
  service_expires_at timestamptz,
  auto_triggers      uuid[] NOT NULL,
  auto_agent         text,
  auto_expires_at    timestamptz,
  updated_by         uuid NOT NULL REFERENCES users (id),
  updated_at         timestamptz NOT NULL,
  CONSTRAINT project_dispatch_service_object CHECK (jsonb_typeof(service_providers) = 'object'),
  CONSTRAINT project_dispatch_service_shape CHECK (
    (service_providers = '{}'::jsonb) = (service_daily_cap IS NULL AND service_expires_at IS NULL)),
  CONSTRAINT project_dispatch_service_cap CHECK (service_daily_cap IS NULL OR service_daily_cap BETWEEN 1 AND 1000),
  CONSTRAINT project_dispatch_auto_shape CHECK (
    (cardinality(auto_triggers) = 0) = (auto_agent IS NULL AND auto_expires_at IS NULL)),
  CONSTRAINT project_dispatch_auto_agent CHECK (auto_agent IS NULL OR auto_agent IN ('claude', 'codex', 'opencode'))
);

ALTER TABLE intents
  ADD COLUMN dispatch               text NOT NULL DEFAULT 'none',
  ADD COLUMN dispatch_agent         text,
  ADD COLUMN dispatch_provider      text,
  ADD COLUMN dispatch_provider_kind text,
  -- Set when the provider is a user's own, which lives on one runner.
  ADD COLUMN dispatch_runner_id     uuid REFERENCES runners (id),
  -- Null for an auto-dispatch.
  ADD COLUMN dispatched_by          uuid REFERENCES users (id),
  ADD COLUMN dispatched_at          timestamptz,
  ADD COLUMN dispatch_expires_at    timestamptz,
  ADD CONSTRAINT intents_dispatch_check CHECK (dispatch IN ('none', 'approved', 'leased', 'started')),
  ADD CONSTRAINT intents_dispatch_provider_kind_check CHECK (dispatch_provider_kind IN ('user', 'service')),
  ADD CONSTRAINT intents_dispatch_shape CHECK ((dispatch = 'none') = (dispatch_agent IS NULL)
    AND (dispatch_agent IS NULL) = (dispatch_provider IS NULL)
    AND (dispatch_agent IS NULL) = (dispatch_provider_kind IS NULL)
    AND (dispatch_agent IS NULL) = (dispatched_at IS NULL)
    AND (dispatch_agent IS NULL) = (dispatch_expires_at IS NULL)
    AND (dispatch_runner_id IS NULL OR dispatch_provider_kind = 'user')),
  ADD CONSTRAINT intents_dispatch_queued CHECK (dispatch <> 'approved' OR status = 'queued');
CREATE INDEX intents_dispatch_approved_idx ON intents (project_id, dispatched_at) WHERE dispatch = 'approved';

ALTER TABLE sessions
  ADD COLUMN runner_id     uuid REFERENCES runners (id),
  ADD COLUMN agent         text,
  ADD COLUMN provider_name text,
  ADD COLUMN provider_kind text,
  ADD COLUMN deadline_at   timestamptz,
  ADD CONSTRAINT sessions_runner_shape CHECK ((runner_id IS NULL) = (agent IS NULL)
    AND (runner_id IS NULL) = (provider_name IS NULL)
    AND (runner_id IS NULL) = (provider_kind IS NULL)
    AND (runner_id IS NULL) = (deadline_at IS NULL)),
  ADD CONSTRAINT sessions_provider_kind_check CHECK (provider_kind IN ('user', 'service'));
CREATE INDEX sessions_runner_live_idx ON sessions (project_id) WHERE runner_id IS NOT NULL AND ended_at IS NULL;

-- Runner tokens: zt_r_, owned by no user, bound to one runner.
ALTER TABLE tokens ADD COLUMN runner_id uuid REFERENCES runners (id);
ALTER TABLE tokens DROP CONSTRAINT tokens_kind_check;
ALTER TABLE tokens ADD CONSTRAINT tokens_kind_check CHECK (kind IN ('user', 'session', 'admin', 'integration', 'runner'));
ALTER TABLE tokens DROP CONSTRAINT tokens_owner;
ALTER TABLE tokens ADD CONSTRAINT tokens_owner CHECK ((kind IN ('integration', 'runner')) = (user_id IS NULL));
ALTER TABLE tokens ADD CONSTRAINT tokens_runner CHECK ((kind = 'runner') = (runner_id IS NOT NULL));

ALTER TABLE audit_log DROP CONSTRAINT audit_log_actor_kind_check;
ALTER TABLE audit_log ADD CONSTRAINT audit_log_actor_kind_check CHECK (actor_kind IN ('user', 'session', 'admin', 'integration', 'system', 'runner'));

ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked', 'question_asked', 'question_escalated', 'question_answered', 'question_expired', 'decision_pending', 'decision_decided', 'claim_released', 'dispatch_expired', 'run_lost', 'run_finished'));

GRANT SELECT, INSERT, UPDATE ON runners, project_dispatch_settings TO zentri_app;
GRANT SELECT, INSERT, DELETE ON runner_projects TO zentri_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON runner_user_providers TO zentri_app;

-- +goose Down
-- Development only.

DELETE FROM notices WHERE kind IN ('dispatch_expired', 'run_lost', 'run_finished');
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked', 'question_asked', 'question_escalated', 'question_answered', 'question_expired', 'decision_pending', 'decision_decided', 'claim_released'));
ALTER TABLE audit_log DROP CONSTRAINT audit_log_actor_kind_check;
ALTER TABLE audit_log ADD CONSTRAINT audit_log_actor_kind_check CHECK (actor_kind IN ('user', 'session', 'admin', 'integration', 'system'));
DELETE FROM tokens WHERE kind = 'runner';
ALTER TABLE tokens DROP CONSTRAINT tokens_runner;
ALTER TABLE tokens DROP CONSTRAINT tokens_owner;
ALTER TABLE tokens ADD CONSTRAINT tokens_owner CHECK ((kind = 'integration') = (user_id IS NULL));
ALTER TABLE tokens DROP CONSTRAINT tokens_kind_check;
ALTER TABLE tokens ADD CONSTRAINT tokens_kind_check CHECK (kind IN ('user', 'session', 'admin', 'integration'));
ALTER TABLE tokens DROP COLUMN runner_id;
ALTER TABLE sessions DROP COLUMN runner_id, DROP COLUMN agent, DROP COLUMN provider_name,
  DROP COLUMN provider_kind, DROP COLUMN deadline_at;
ALTER TABLE intents DROP COLUMN dispatch, DROP COLUMN dispatch_agent, DROP COLUMN dispatch_provider,
  DROP COLUMN dispatch_provider_kind, DROP COLUMN dispatch_runner_id, DROP COLUMN dispatched_by,
  DROP COLUMN dispatched_at, DROP COLUMN dispatch_expires_at;
REVOKE ALL ON runners, runner_projects, runner_user_providers, project_dispatch_settings FROM zentri_app;
DROP TABLE project_dispatch_settings;
DROP TABLE runner_user_providers;
DROP TABLE runner_projects;
DROP TABLE runners;
