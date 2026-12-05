-- SPDX-License-Identifier: Apache-2.0
--
-- M9 slice C: auto-merge eligibility and budgets.
-- Design: docs/adr/0022-automerge-eligibility.md
--
-- automerge_settings holds one row per project that a lead configured. No
-- row means the check is off and the project has no budgets. Budgets live
-- here, set by a lead, and never come from the pull request under review.
--
-- budget_results holds every metric value CI reported for a commit. A
-- verdict reads the worst value per metric, so a second, better report
-- cannot hide a failing one.

-- +goose Up

CREATE TABLE automerge_settings (
  project_id uuid PRIMARY KEY REFERENCES projects (id),
  enabled    boolean NOT NULL,
  -- [{"metric": "bundle_kb", "max": 250}, ...]
  budgets    jsonb NOT NULL,
  updated_by uuid NOT NULL REFERENCES users (id),
  updated_at timestamptz NOT NULL,
  CONSTRAINT automerge_settings_budgets_array CHECK (jsonb_typeof(budgets) = 'array')
);

CREATE TABLE budget_results (
  id         uuid PRIMARY KEY,
  project_id uuid NOT NULL REFERENCES projects (id),
  head_sha   text NOT NULL,
  metric     text NOT NULL,
  value      double precision NOT NULL,
  -- The integration token that reported it.
  token_id   uuid NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT budget_results_sha_format CHECK (head_sha ~ '^([0-9a-f]{40}|[0-9a-f]{64})$'),
  CONSTRAINT budget_results_metric_format CHECK (metric ~ '^[a-z0-9][a-z0-9_.-]{0,63}$'),
  CONSTRAINT budget_results_value_finite CHECK (value NOT IN ('NaN', 'Infinity', '-Infinity'))
);

CREATE INDEX budget_results_commit_idx ON budget_results (project_id, head_sha);

GRANT SELECT, INSERT ON automerge_settings, budget_results TO zentri_app;
GRANT UPDATE (enabled, budgets, updated_by, updated_at) ON automerge_settings TO zentri_app;

-- +goose Down
-- Development only.

REVOKE ALL ON automerge_settings, budget_results FROM zentri_app;
DROP TABLE budget_results;
DROP TABLE automerge_settings;
