-- SPDX-License-Identifier: Apache-2.0
--
-- M5 slice B: Slack identity links, link codes, and the delivery outbox.
-- Design: docs/adr/0010-slack-bot.md
--
-- The rules in 00001 hold here too: no now() defaults and named CHECK enums
-- mirrored in server/internal/domain. zentri_app may DELETE only slack_links,
-- because unlinking removes the row. A link is replaced by a delete and an
-- insert, so it is never updated. Codes and deliveries get UPDATE only on
-- the columns their state changes write, and every such UPDATE names the
-- state it leaves in its WHERE.

-- +goose Up

-- One Slack user tied to one Zentri user. Each side is unique. linked_by is
-- the user who minted the code: the user, or an admin on their behalf.
CREATE TABLE slack_links (
  user_id       uuid NOT NULL REFERENCES users (id),
  org_id        uuid NOT NULL REFERENCES orgs (id),
  slack_team_id text NOT NULL,
  slack_user_id text NOT NULL,
  linked_at     timestamptz NOT NULL,
  linked_by     uuid NOT NULL REFERENCES users (id),
  CONSTRAINT slack_links_pkey PRIMARY KEY (user_id),
  CONSTRAINT slack_links_slack_user_unique UNIQUE (org_id, slack_team_id, slack_user_id),
  CONSTRAINT slack_links_team_format CHECK (slack_team_id ~ '^T[A-Z0-9]{2,20}$'),
  CONSTRAINT slack_links_user_format CHECK (slack_user_id ~ '^[UW][A-Z0-9]{2,20}$')
);

-- A single-use code that proves the Zentri side of a link. Only its SHA-256
-- hash is stored.
CREATE TABLE slack_link_codes (
  id         uuid PRIMARY KEY,
  org_id     uuid NOT NULL REFERENCES orgs (id),
  user_id    uuid NOT NULL REFERENCES users (id),
  code_hash  bytea NOT NULL,
  created_by uuid NOT NULL REFERENCES users (id),
  created_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  used_at    timestamptz,
  CONSTRAINT slack_link_codes_code_hash_unique UNIQUE (code_hash),
  CONSTRAINT slack_link_codes_code_hash_length CHECK (octet_length(code_hash) = 32)
);

-- One user notice on its way to one linked Slack user. A row is written in
-- the notice's own transaction. The bot leases due rows and acknowledges
-- each one. kind has no CHECK, so a new notice kind never fails the change
-- that produced it.
CREATE TABLE slack_deliveries (
  id              uuid PRIMARY KEY,
  org_id          uuid NOT NULL REFERENCES orgs (id),
  user_id         uuid NOT NULL REFERENCES users (id),
  slack_team_id   text NOT NULL,
  slack_user_id   text NOT NULL,
  kind            text NOT NULL,
  text            text NOT NULL,
  payload         jsonb NOT NULL,
  status          text NOT NULL,
  attempts        integer NOT NULL,
  next_attempt_at timestamptz NOT NULL,
  leased_until    timestamptz,
  lease_id        uuid,
  last_error_type text,
  created_at      timestamptz NOT NULL,
  delivered_at    timestamptz,
  CONSTRAINT slack_deliveries_status_check CHECK (status IN ('pending', 'delivered', 'dead')),
  CONSTRAINT slack_deliveries_last_error_type_check CHECK (last_error_type IN ('slack_rate_limited', 'slack_unavailable', 'slack_rejected', 'timeout')),
  CONSTRAINT slack_deliveries_attempts_range CHECK (attempts >= 0),
  CONSTRAINT slack_deliveries_payload_object CHECK (jsonb_typeof(payload) = 'object'),
  CONSTRAINT slack_deliveries_delivered_at CHECK ((status = 'delivered') = (delivered_at IS NOT NULL))
);

-- The lease scan: an org's pending rows, soonest first.
CREATE INDEX slack_deliveries_due_idx ON slack_deliveries (org_id, next_attempt_at, id) WHERE status = 'pending';

GRANT SELECT, INSERT, DELETE ON slack_links TO zentri_app;
GRANT SELECT, INSERT ON slack_link_codes, slack_deliveries TO zentri_app;
GRANT UPDATE (used_at) ON slack_link_codes TO zentri_app;
GRANT UPDATE (status, attempts, next_attempt_at, leased_until, lease_id, last_error_type, delivered_at) ON slack_deliveries TO zentri_app;

-- +goose Down
-- Development only.

REVOKE ALL ON slack_links, slack_link_codes, slack_deliveries FROM zentri_app;
DROP TABLE slack_deliveries;
DROP TABLE slack_link_codes;
DROP TABLE slack_links;
