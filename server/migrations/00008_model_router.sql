-- SPDX-License-Identifier: Apache-2.0
--
-- M5 model router: a project's router settings and the route each session
-- got.
-- Design: docs/adr/0011-model-router.md
--
-- The rules in 00001 hold here too: no now() defaults, named CHECK enums
-- mirrored in server/internal/domain, and no DELETE for zentri_app.
-- session_routes is insert-only.

-- +goose Up

-- A project's router. No row means the router is off. config holds the
-- per-agent models, the project's extra terms, and the LLM switch, as
-- router.Config validated them.
CREATE TABLE project_routers (
  project_id uuid PRIMARY KEY REFERENCES projects (id),
  enabled    boolean NOT NULL DEFAULT false,
  config     jsonb NOT NULL,
  updated_at timestamptz NOT NULL,
  updated_by uuid NOT NULL REFERENCES users (id)
);

-- The route a session started with, recorded in the transaction that
-- created the session. A project with the router off records none. tier,
-- rule, and classifier are NULL only when no prompt was there to classify.
-- model is set exactly when the route applied one.
CREATE TABLE session_routes (
  session_id uuid PRIMARY KEY REFERENCES sessions (id),
  project_id uuid NOT NULL REFERENCES projects (id),
  agent      text NOT NULL,
  auth       text NOT NULL,
  tier       text,
  model      text,
  rule       text,
  classifier text,
  skipped    text,
  created_at timestamptz NOT NULL,
  CONSTRAINT session_routes_agent_check CHECK (agent IN ('claude', 'codex', 'opencode')),
  CONSTRAINT session_routes_auth_check CHECK (auth IN ('api_key', 'subscription')),
  CONSTRAINT session_routes_tier_check CHECK (tier IN ('cheap', 'frontier')),
  CONSTRAINT session_routes_rule_check CHECK (rule IN ('frontier_term', 'long_prompt', 'cheap_term', 'short_prompt', 'default')),
  CONSTRAINT session_routes_classifier_check CHECK (classifier IN ('rules', 'llm')),
  CONSTRAINT session_routes_skipped_check CHECK (skipped IN ('subscription', 'no_model', 'no_prompt')),
  CONSTRAINT session_routes_classified CHECK (num_nulls(tier, rule, classifier) IN (0, 3)),
  CONSTRAINT session_routes_unclassified_no_prompt CHECK ((tier IS NULL) = (skipped IS NOT DISTINCT FROM 'no_prompt')),
  CONSTRAINT session_routes_model_applied CHECK ((model IS NOT NULL) = (skipped IS NULL)),
  CONSTRAINT session_routes_subscription_skipped CHECK (auth = 'api_key' OR skipped IS NOT NULL)
);
CREATE INDEX session_routes_project_created_idx ON session_routes (project_id, created_at);

GRANT SELECT, INSERT, UPDATE ON project_routers TO zentri_app;
GRANT SELECT, INSERT ON session_routes TO zentri_app;

-- +goose Down

REVOKE ALL ON project_routers, session_routes FROM zentri_app;
DROP TABLE session_routes;
DROP TABLE project_routers;
