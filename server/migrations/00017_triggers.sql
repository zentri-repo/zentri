-- SPDX-License-Identifier: Apache-2.0
--
-- M9 slice B: triggers. A lead defines them per project, and each firing
-- registers an intent through the dedup pipeline as the trigger's owner.
-- Design: docs/adr/0021-triggers.md
--
-- A trigger is a schedule (5-field cron in UTC), a signed webhook, or a
-- Slack channel. zentri_app holds no DELETE, so a deleted trigger keeps its
-- row with deleted_at set, and its events stay for the audit trail.
--
-- trigger_events holds one row per delivery. Its (trigger_id, delivery_id)
-- key refuses a replayed webhook, a second coordinator firing the same
-- scheduled minute, and a Slack message the bot sends twice.

-- +goose Up

CREATE TABLE triggers (
  id            uuid PRIMARY KEY,
  project_id    uuid NOT NULL REFERENCES projects (id),
  kind          text NOT NULL,
  name          text NOT NULL,
  prompt        text NOT NULL,
  -- The user the trigger registers intents as: its creator, or whoever
  -- changed it last.
  owner_id      uuid NOT NULL REFERENCES users (id),
  enabled       boolean NOT NULL,
  max_per_hour  integer NOT NULL,
  schedule      text,
  next_run_at   timestamptz,
  -- The webhook's HMAC key, sealed with the data key and bound to the
  -- project and the trigger.
  secret_sealed bytea,
  slack_channel text,
  events        text[] NOT NULL,
  labels        text[] NOT NULL,
  created_at    timestamptz NOT NULL,
  updated_at    timestamptz NOT NULL,
  deleted_at    timestamptz,
  CONSTRAINT triggers_kind_check CHECK (kind IN ('schedule', 'webhook', 'slack')),
  CONSTRAINT triggers_name_format CHECK (name ~ '^[a-z0-9][a-z0-9._-]{0,62}$'),
  CONSTRAINT triggers_prompt_length CHECK (octet_length(prompt) BETWEEN 1 AND 8192),
  CONSTRAINT triggers_max_per_hour_range CHECK (max_per_hour BETWEEN 1 AND 1000),
  CONSTRAINT triggers_schedule_shape CHECK ((kind = 'schedule') = (schedule IS NOT NULL AND next_run_at IS NOT NULL)),
  CONSTRAINT triggers_webhook_shape CHECK ((kind = 'webhook') = (secret_sealed IS NOT NULL)),
  CONSTRAINT triggers_slack_shape CHECK ((kind = 'slack') = (slack_channel IS NOT NULL))
);

-- A live trigger's name is unique in its project.
CREATE UNIQUE INDEX triggers_project_name_live ON triggers (project_id, name) WHERE deleted_at IS NULL;
-- The scheduler's scan.
CREATE INDEX triggers_due_idx ON triggers (next_run_at) WHERE kind = 'schedule' AND enabled AND deleted_at IS NULL;
-- A Slack message looks up the channel's triggers.
CREATE INDEX triggers_slack_channel_idx ON triggers (slack_channel) WHERE kind = 'slack' AND deleted_at IS NULL;

CREATE TABLE trigger_events (
  id          uuid PRIMARY KEY,
  trigger_id  uuid NOT NULL REFERENCES triggers (id),
  delivery_id text NOT NULL,
  outcome     text NOT NULL,
  reason      text,
  intent_id   uuid REFERENCES intents (id),
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  CONSTRAINT trigger_events_outcome_check CHECK (outcome IN ('pending', 'registered', 'joined', 'skipped', 'failed')),
  CONSTRAINT trigger_events_delivery_length CHECK (octet_length(delivery_id) BETWEEN 1 AND 200),
  CONSTRAINT trigger_events_delivery_unique UNIQUE (trigger_id, delivery_id)
);

-- The hourly cap and the recent-events list.
CREATE INDEX trigger_events_recent_idx ON trigger_events (trigger_id, created_at);

ALTER TABLE intents ADD COLUMN trigger_id uuid REFERENCES triggers (id);

GRANT SELECT, INSERT ON triggers, trigger_events TO zentri_app;
GRANT UPDATE (name, prompt, owner_id, enabled, max_per_hour, schedule, next_run_at, secret_sealed, events, labels,
  updated_at, deleted_at) ON triggers TO zentri_app;
GRANT UPDATE (outcome, reason, intent_id, updated_at) ON trigger_events TO zentri_app;

-- +goose Down
-- Development only.

ALTER TABLE intents DROP COLUMN trigger_id;
REVOKE ALL ON triggers, trigger_events FROM zentri_app;
DROP TABLE trigger_events;
DROP TABLE triggers;
