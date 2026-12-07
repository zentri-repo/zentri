-- SPDX-License-Identifier: Apache-2.0
--
-- M9 slice E2: the opt-in retro loop.
-- Design: docs/adr/0023-workflow-skills-and-retro.md, "E2 as built".
--
-- A lead turns retro on in a project's dispatch settings. When a runner
-- finishes a session done or needs_human with at least one signal, the
-- finish transaction writes one retro_queue row. The coordinator's sweep
-- registers a queued retro intent for each pending row, outside that
-- transaction, because registration calls the models. A retro intent
-- names the session it reviews, so a session gets at most one, and a
-- retro's own session never gets one.

-- +goose Up

ALTER TABLE project_dispatch_settings ADD COLUMN retro boolean NOT NULL DEFAULT false;

ALTER TABLE intents ADD COLUMN retro_of_session_id uuid REFERENCES sessions (id);
CREATE UNIQUE INDEX intents_retro_of_session_idx ON intents (retro_of_session_id) WHERE retro_of_session_id IS NOT NULL;

CREATE TABLE retro_queue (
  session_id       uuid PRIMARY KEY REFERENCES sessions (id),
  project_id       uuid NOT NULL REFERENCES projects (id),
  outcome          text NOT NULL,
  status           text NOT NULL,
  -- The signals counted at finish, so the pull request body needs no
  -- session text.
  questions        integer NOT NULL,
  repeat_questions integer NOT NULL,
  claim_conflicts  integer NOT NULL,
  unclaimed_edits  integer NOT NULL,
  failed_checks    integer NOT NULL,
  attempts         integer NOT NULL DEFAULT 0,
  intent_id        uuid REFERENCES intents (id),
  reason           text,
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL,
  CONSTRAINT retro_queue_outcome_check CHECK (outcome IN ('done', 'needs_human')),
  CONSTRAINT retro_queue_status_check CHECK (status IN ('pending', 'queued', 'skipped')),
  CONSTRAINT retro_queue_queued_shape CHECK ((status = 'queued') = (intent_id IS NOT NULL)),
  CONSTRAINT retro_queue_counts_check CHECK (questions >= 0 AND repeat_questions >= 0 AND claim_conflicts >= 0
    AND unclaimed_edits >= 0 AND failed_checks >= 0 AND attempts >= 0),
  CONSTRAINT retro_queue_reason_length CHECK (reason IS NULL OR length(reason) <= 200)
);
CREATE INDEX retro_queue_project_day_idx ON retro_queue (project_id, created_at);
CREATE INDEX retro_queue_pending_idx ON retro_queue (created_at) WHERE status = 'pending';

GRANT SELECT, INSERT, UPDATE ON retro_queue TO zentri_app;

-- +goose Down
-- Development only.

REVOKE ALL ON retro_queue FROM zentri_app;
DROP TABLE retro_queue;
DROP INDEX intents_retro_of_session_idx;
ALTER TABLE intents DROP COLUMN retro_of_session_id;
ALTER TABLE project_dispatch_settings DROP COLUMN retro;
