-- SPDX-License-Identifier: Apache-2.0
--
-- M9 slice D3: the GitHub App opens a runner's pull request.
-- Design: docs/adr/0019-factory-runner.md, section 5 and "D3 as built".
--
-- A runner that finishes done or needs_human with a pushed branch leaves
-- one row here. The GitHub App leases pending rows with an integration
-- token that has runs:pr, opens the pull request, and acks the row. The
-- coordinator makes no outbound call: a row waits until the App is back.

-- +goose Up

CREATE TABLE run_pull_requests (
  session_id      uuid PRIMARY KEY REFERENCES sessions (id),
  org_id          uuid NOT NULL REFERENCES orgs (id),
  project_id      uuid NOT NULL REFERENCES projects (id),
  intent_id       uuid NOT NULL REFERENCES intents (id),
  -- The session's own branch, checked by the finish call (T86).
  branch          text NOT NULL,
  outcome         text NOT NULL,
  status          text NOT NULL,
  -- Leases so far. A row whose last lease ran out without an ack, at the
  -- cap, becomes dead.
  attempts        integer NOT NULL,
  lease_id        uuid,
  leased_until    timestamptz,
  next_attempt_at timestamptz NOT NULL,
  number          integer,
  url             text,
  created_at      timestamptz NOT NULL,
  opened_at       timestamptz,
  CONSTRAINT run_pull_requests_outcome_check CHECK (outcome IN ('done', 'needs_human')),
  CONSTRAINT run_pull_requests_status_check CHECK (status IN ('pending', 'opened', 'dead')),
  CONSTRAINT run_pull_requests_branch_format CHECK (branch ~ '^zentri/[a-z0-9-]{1,200}-[0-9a-f]{8}$'),
  CONSTRAINT run_pull_requests_opened_shape CHECK ((status = 'opened') = (number IS NOT NULL)
    AND (number IS NULL) = (url IS NULL) AND (number IS NULL) = (opened_at IS NULL)),
  CONSTRAINT run_pull_requests_number_positive CHECK (number IS NULL OR number > 0),
  CONSTRAINT run_pull_requests_url_https CHECK (url IS NULL OR (url ~ '^https://' AND length(url) <= 2048)),
  CONSTRAINT run_pull_requests_attempts_bounded CHECK (attempts >= 0)
);
CREATE INDEX run_pull_requests_pending_idx ON run_pull_requests (org_id, next_attempt_at) WHERE status = 'pending';

ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked', 'question_asked', 'question_escalated', 'question_answered', 'question_expired', 'decision_pending', 'decision_decided', 'claim_released', 'dispatch_expired', 'run_lost', 'run_finished', 'run_pr_opened'));

GRANT SELECT, INSERT, UPDATE ON run_pull_requests TO zentri_app;

-- +goose Down
-- Development only.

DELETE FROM notices WHERE kind = 'run_pr_opened';
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked', 'question_asked', 'question_escalated', 'question_answered', 'question_expired', 'decision_pending', 'decision_decided', 'claim_released', 'dispatch_expired', 'run_lost', 'run_finished'));
REVOKE ALL ON run_pull_requests FROM zentri_app;
DROP TABLE run_pull_requests;
