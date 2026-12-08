-- SPDX-License-Identifier: Apache-2.0
--
-- M9 slice G: factory metrics in zt stats.
-- Design: docs/adr/0025-factory-metrics.md.
--
-- sessions.run_outcome keeps how a runner finished its run, which until now
-- lived only in the audit log. A lost run keeps it NULL and ends abandoned.
--
-- The GitHub App reports what happens to a run's pull request. The columns
-- on run_pull_requests hold the last state applied, ordered by GitHub's own
-- updated_at (github_at). A merge is terminal. run_pr_reviews keeps one row
-- per human review: its GitHub ID, its state and when it was submitted. No
-- login, body or other text from GitHub is stored.

-- +goose Up

ALTER TABLE sessions ADD COLUMN run_outcome text;
ALTER TABLE sessions
  ADD CONSTRAINT sessions_run_outcome_check CHECK (run_outcome IN ('done', 'failed', 'needs_human')),
  ADD CONSTRAINT sessions_run_outcome_runner CHECK (run_outcome IS NULL OR runner_id IS NOT NULL);

UPDATE sessions s SET run_outcome = a.outcome
FROM (
  SELECT DISTINCT ON (detail->>'session_id') detail->>'session_id' AS session_id, detail->>'outcome' AS outcome
  FROM audit_log
  WHERE action = 'run.finish' AND detail->>'outcome' IN ('done', 'failed', 'needs_human')
  ORDER BY detail->>'session_id', seq DESC
) a
WHERE s.id::text = a.session_id AND s.runner_id IS NOT NULL;

ALTER TABLE run_pull_requests
  ADD COLUMN ready_at   timestamptz,
  ADD COLUMN closed_at  timestamptz,
  ADD COLUMN merged_at  timestamptz,
  ADD COLUMN merge_kind text,
  ADD COLUMN auto_merge boolean,
  ADD COLUMN github_at  timestamptz,
  ADD CONSTRAINT run_pull_requests_merge_kind_check CHECK (merge_kind IN ('auto', 'human', 'other')),
  ADD CONSTRAINT run_pull_requests_merge_shape CHECK ((merged_at IS NULL) = (merge_kind IS NULL)
    AND (merged_at IS NULL OR closed_at IS NOT NULL)),
  ADD CONSTRAINT run_pull_requests_github_shape CHECK (github_at IS NOT NULL OR
    (ready_at IS NULL AND closed_at IS NULL AND merged_at IS NULL AND auto_merge IS NULL));
CREATE INDEX run_pull_requests_merged_idx ON run_pull_requests (project_id, merged_at) WHERE merged_at IS NOT NULL;

CREATE TABLE run_pr_reviews (
  review_id    bigint PRIMARY KEY,
  session_id   uuid NOT NULL REFERENCES run_pull_requests (session_id),
  org_id       uuid NOT NULL REFERENCES orgs (id),
  project_id   uuid NOT NULL REFERENCES projects (id),
  state        text NOT NULL,
  submitted_at timestamptz NOT NULL,
  CONSTRAINT run_pr_reviews_id_positive CHECK (review_id > 0),
  CONSTRAINT run_pr_reviews_state_check CHECK (state IN ('approved', 'changes_requested', 'commented', 'dismissed'))
);
CREATE INDEX run_pr_reviews_session_idx ON run_pr_reviews (session_id);

-- zentri_app already has UPDATE on sessions (00001) and run_pull_requests
-- (00020). The new table gets no DELETE and updates only its state.
GRANT SELECT, INSERT ON run_pr_reviews TO zentri_app;
GRANT UPDATE (state) ON run_pr_reviews TO zentri_app;

-- +goose Down
-- Development only.

REVOKE ALL ON run_pr_reviews FROM zentri_app;
DROP TABLE run_pr_reviews;
DROP INDEX run_pull_requests_merged_idx;
ALTER TABLE run_pull_requests
  DROP CONSTRAINT run_pull_requests_github_shape,
  DROP CONSTRAINT run_pull_requests_merge_shape,
  DROP CONSTRAINT run_pull_requests_merge_kind_check,
  DROP COLUMN github_at,
  DROP COLUMN auto_merge,
  DROP COLUMN merge_kind,
  DROP COLUMN merged_at,
  DROP COLUMN closed_at,
  DROP COLUMN ready_at;
ALTER TABLE sessions DROP CONSTRAINT sessions_run_outcome_runner, DROP CONSTRAINT sessions_run_outcome_check;
ALTER TABLE sessions DROP COLUMN run_outcome;
