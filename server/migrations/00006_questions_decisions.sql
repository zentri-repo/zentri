-- SPDX-License-Identifier: Apache-2.0
--
-- M5 questions, answers, decisions, reviews, and PRDs.
-- Design: docs/adr/0009-questions-decisions-approvals.md
--
-- The rules in 00001 hold here too: no now() defaults, named CHECK enums
-- mirrored in server/internal/domain, and no DELETE for zentri_app. Answers,
-- reviews, and PRD revisions are insert-only. questions and decisions get
-- UPDATE only on the columns their state changes write, and every such
-- UPDATE names the state it leaves in its WHERE.

-- +goose Up

-- An admin may set a user's reading level at creation. NULL means the role
-- decides: plain below engineer, technical from engineer up.
ALTER TABLE users ADD COLUMN skill_level text;
ALTER TABLE users ADD CONSTRAINT users_skill_level_check CHECK (skill_level IN ('plain', 'technical'));

-- A question a session asks a person. text, context, and options are the
-- agent's words after the secret scan. phrased_text is what the recipient
-- reads first, rendered for phrased_for by phrased_by. The embedding matches
-- earlier answered questions only when embedding_model is the same.
CREATE TABLE questions (
  id              uuid PRIMARY KEY,
  org_id          uuid NOT NULL REFERENCES orgs (id),
  project_id      uuid NOT NULL REFERENCES projects (id),
  session_id      uuid NOT NULL REFERENCES sessions (id),
  intent_id       uuid REFERENCES intents (id),
  asked_by        uuid NOT NULL REFERENCES users (id),
  recipient_id    uuid NOT NULL REFERENCES users (id),
  kind            text NOT NULL,
  answer_floor    text NOT NULL,
  text            text NOT NULL,
  context         text,
  options         text[] NOT NULL,
  blocking        boolean NOT NULL,
  phrased_text    text NOT NULL,
  phrased_for     text NOT NULL,
  phrased_by      text NOT NULL,
  redacted        boolean NOT NULL,
  embedding       vector(768),
  embedding_model text,
  status          text NOT NULL,
  created_at      timestamptz NOT NULL,
  remind_at       timestamptz NOT NULL,
  escalate_at     timestamptz NOT NULL,
  expire_at       timestamptz NOT NULL,
  reminded_at     timestamptz,
  escalated_at    timestamptz,
  closed_at       timestamptz,
  CONSTRAINT questions_kind_check CHECK (kind IN ('product', 'technical')),
  CONSTRAINT questions_answer_floor_check CHECK (answer_floor IN ('viewer', 'requester', 'engineer', 'lead', 'admin')),
  CONSTRAINT questions_phrased_for_check CHECK (phrased_for IN ('plain', 'technical')),
  CONSTRAINT questions_phrased_by_check CHECK (phrased_by IN ('template', 'llm')),
  CONSTRAINT questions_status_check CHECK (status IN ('open', 'answered', 'expired')),
  CONSTRAINT questions_closed_at_terminal CHECK ((closed_at IS NOT NULL) = (status IN ('answered', 'expired'))),
  CONSTRAINT questions_options_max CHECK (cardinality(options) <= 6),
  CONSTRAINT questions_deadlines_ordered CHECK (created_at <= remind_at AND remind_at <= escalate_at AND escalate_at <= expire_at),
  CONSTRAINT questions_embedding_has_model CHECK (embedding IS NULL OR embedding_model IS NOT NULL)
);
CREATE INDEX questions_project_idx ON questions (project_id, created_at DESC, id DESC);
CREATE INDEX questions_open_idx ON questions (created_at) WHERE status = 'open';
CREATE INDEX questions_session_open_idx ON questions (session_id) WHERE status = 'open';
CREATE INDEX questions_reuse_idx ON questions (project_id, kind) WHERE status = 'answered';

-- One answer per question. A person's answer names who gave it. A reused
-- answer names the person's answer it copies and the cosine of the match.
CREATE TABLE answers (
  id           uuid PRIMARY KEY,
  question_id  uuid NOT NULL REFERENCES questions (id),
  source       text NOT NULL,
  answered_by  uuid REFERENCES users (id),
  reused_from  uuid REFERENCES answers (id),
  similarity   double precision,
  option_index integer,
  text         text NOT NULL,
  redacted     boolean NOT NULL,
  created_at   timestamptz NOT NULL,
  CONSTRAINT answers_question_unique UNIQUE (question_id),
  CONSTRAINT answers_source_check CHECK (source IN ('human', 'reuse')),
  CONSTRAINT answers_source_shape CHECK (
    (source = 'human' AND answered_by IS NOT NULL AND reused_from IS NULL AND similarity IS NULL)
    OR (source = 'reuse' AND answered_by IS NULL AND reused_from IS NOT NULL AND similarity IS NOT NULL)),
  CONSTRAINT answers_option_index_range CHECK (option_index IS NULL OR option_index BETWEEN 1 AND 6)
);
CREATE INDEX answers_created_idx ON answers (created_at);

-- A decision record (an ADR) a session proposes. risk_stated is what the
-- agent said, and risk is never lower. A low decision is accepted at once.
-- A high one stays proposed until one review.
CREATE TABLE decisions (
  id              uuid PRIMARY KEY,
  org_id          uuid NOT NULL REFERENCES orgs (id),
  project_id      uuid NOT NULL REFERENCES projects (id),
  session_id      uuid NOT NULL REFERENCES sessions (id),
  intent_id       uuid REFERENCES intents (id),
  proposed_by     uuid NOT NULL REFERENCES users (id),
  title           text NOT NULL,
  context         text NOT NULL,
  decision        text NOT NULL,
  consequences    text NOT NULL,
  alternatives    text,
  risk            text NOT NULL,
  risk_stated     text NOT NULL,
  risk_reason     text,
  status          text NOT NULL,
  supersedes      uuid REFERENCES decisions (id),
  redacted        boolean NOT NULL,
  embedding       vector(768),
  embedding_model text,
  created_at      timestamptz NOT NULL,
  reminded_at     timestamptz,
  decided_at      timestamptz,
  CONSTRAINT decisions_id_proposer_unique UNIQUE (id, proposed_by),
  CONSTRAINT decisions_risk_check CHECK (risk IN ('low', 'high')),
  CONSTRAINT decisions_risk_stated_check CHECK (risk_stated IN ('low', 'high')),
  CONSTRAINT decisions_risk_never_lowered CHECK (risk = 'high' OR risk_stated = 'low'),
  CONSTRAINT decisions_status_check CHECK (status IN ('proposed', 'accepted', 'rejected', 'superseded')),
  CONSTRAINT decisions_decided_at_set CHECK ((decided_at IS NULL) = (status = 'proposed')),
  CONSTRAINT decisions_supersedes_other CHECK (supersedes IS NULL OR supersedes <> id),
  CONSTRAINT decisions_embedding_has_model CHECK (embedding IS NULL OR embedding_model IS NOT NULL)
);
CREATE INDEX decisions_project_idx ON decisions (project_id, created_at DESC, id DESC);
CREATE INDEX decisions_session_idx ON decisions (session_id);
CREATE INDEX decisions_pending_idx ON decisions (created_at) WHERE status = 'proposed';

-- One review per decision. The foreign key carries the proposer, so the
-- database itself refuses a review by the proposer (T2).
CREATE TABLE decision_reviews (
  id          uuid PRIMARY KEY,
  decision_id uuid NOT NULL,
  proposed_by uuid NOT NULL,
  reviewer_id uuid NOT NULL REFERENCES users (id),
  verdict     text NOT NULL,
  comment     text,
  redacted    boolean NOT NULL,
  created_at  timestamptz NOT NULL,
  CONSTRAINT decision_reviews_decision_fk FOREIGN KEY (decision_id, proposed_by) REFERENCES decisions (id, proposed_by),
  CONSTRAINT decision_reviews_decision_unique UNIQUE (decision_id),
  CONSTRAINT decision_reviews_verdict_check CHECK (verdict IN ('approved', 'rejected')),
  CONSTRAINT decision_reviews_not_proposer CHECK (reviewer_id <> proposed_by)
);
CREATE INDEX decision_reviews_created_idx ON decision_reviews (created_at);

-- Each revision of an intent's PRD. The newest revision is the PRD.
CREATE TABLE prd_revisions (
  id         uuid PRIMARY KEY,
  project_id uuid NOT NULL REFERENCES projects (id),
  intent_id  uuid NOT NULL REFERENCES intents (id),
  revision   integer NOT NULL,
  title      text NOT NULL,
  body       text NOT NULL,
  session_id uuid NOT NULL REFERENCES sessions (id),
  author_id  uuid NOT NULL REFERENCES users (id),
  redacted   boolean NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT prd_revisions_intent_revision_unique UNIQUE (intent_id, revision),
  CONSTRAINT prd_revisions_revision_positive CHECK (revision > 0)
);

ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked', 'question_asked', 'question_escalated', 'question_answered', 'question_expired', 'decision_pending', 'decision_decided'));

GRANT SELECT, INSERT ON questions, answers, decisions, decision_reviews, prd_revisions TO zentri_app;
GRANT UPDATE (status, reminded_at, escalated_at, closed_at) ON questions TO zentri_app;
GRANT UPDATE (status, reminded_at, decided_at) ON decisions TO zentri_app;

-- +goose Down
-- Development only.

REVOKE ALL ON questions, answers, decisions, decision_reviews, prd_revisions FROM zentri_app;
DROP TABLE prd_revisions;
DROP TABLE decision_reviews;
DROP TABLE decisions;
DROP TABLE answers;
DROP TABLE questions;
DELETE FROM notices WHERE kind IN ('question_asked', 'question_escalated', 'question_answered', 'question_expired', 'decision_pending', 'decision_decided');
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked'));
ALTER TABLE users DROP COLUMN skill_level;
