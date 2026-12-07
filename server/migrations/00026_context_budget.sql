-- SPDX-License-Identifier: Apache-2.0
--
-- M9 slice F2: a per-session context budget.
-- Design: docs/adr/0024-curated-knowledge-base.md, "F2 as built".
--
-- A project sets how many bytes of knowledge-base results each of its
-- sessions may receive. session_context_usage holds what one session has
-- received, and its row is the lock that keeps two searches at once from
-- overspending. session_context_items lists what went in, one row per
-- item, at most 200 per session; serves past that only add to the totals.
-- Titles are not copied here. A read joins each item to its source in the
-- session's project.

-- +goose Up

ALTER TABLE projects ADD COLUMN context_budget_bytes integer NOT NULL DEFAULT 65536;
ALTER TABLE projects ADD CONSTRAINT projects_context_budget_range
  CHECK (context_budget_bytes BETWEEN 0 AND 1048576);
GRANT UPDATE (context_budget_bytes) ON projects TO zentri_app;

CREATE TABLE session_context_usage (
  session_id      uuid PRIMARY KEY REFERENCES sessions (id),
  org_id          uuid NOT NULL REFERENCES orgs (id),
  project_id      uuid NOT NULL REFERENCES projects (id),
  used_bytes      bigint NOT NULL CHECK (used_bytes >= 0),
  -- Serves after the session listed 200 items. Their bytes are in used_bytes.
  unlisted_serves integer NOT NULL CHECK (unlisted_serves >= 0),
  updated_at      timestamptz NOT NULL
);

CREATE TABLE session_context_items (
  session_id      uuid NOT NULL REFERENCES session_context_usage (session_id),
  kind            text NOT NULL CHECK (kind IN ('decision', 'question', 'prd', 'document')),
  item_id         uuid NOT NULL,
  bytes           bigint NOT NULL CHECK (bytes > 0),
  times           integer NOT NULL CHECK (times > 0),
  first_served_at timestamptz NOT NULL,
  last_served_at  timestamptz NOT NULL,
  PRIMARY KEY (session_id, kind, item_id)
);

GRANT SELECT, INSERT ON session_context_usage, session_context_items TO zentri_app;
GRANT UPDATE (used_bytes, unlisted_serves, updated_at) ON session_context_usage TO zentri_app;
GRANT UPDATE (bytes, times, last_served_at) ON session_context_items TO zentri_app;

-- +goose Down
-- Development only.

REVOKE ALL ON session_context_items, session_context_usage FROM zentri_app;
DROP TABLE session_context_items;
DROP TABLE session_context_usage;
REVOKE UPDATE (context_budget_bytes) ON projects FROM zentri_app;
ALTER TABLE projects DROP CONSTRAINT projects_context_budget_range;
ALTER TABLE projects DROP COLUMN context_budget_bytes;
