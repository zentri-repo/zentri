-- SPDX-License-Identifier: Apache-2.0
--
-- M3 MCP endpoint and agent adapters. Design: docs/adr/0007-mcp-and-agent-adapters.md
--
-- The rules in 00001 hold here too: no now() defaults, named CHECK enums
-- mirrored in server/internal/domain, and no DELETE for zentri_app.

-- +goose Up

-- Notices ride along on tool results as a digest. delivered_at marks the ones
-- a digest already showed. A repeat of the same unacked notice bumps count on
-- one row instead of adding rows.
ALTER TABLE notices ADD COLUMN delivered_at timestamptz;
ALTER TABLE notices ADD COLUMN dedup_key text;
ALTER TABLE notices ADD COLUMN count integer NOT NULL DEFAULT 1;
ALTER TABLE notices ADD CONSTRAINT notices_count_positive CHECK (count > 0);
CREATE UNIQUE INDEX notices_dedup_idx ON notices (session_id, dedup_key)
  WHERE acked_at IS NULL AND dedup_key IS NOT NULL;
CREATE INDEX notices_undelivered_idx ON notices (session_id, created_at)
  WHERE acked_at IS NULL AND delivered_at IS NULL AND session_id IS NOT NULL;
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note'));

-- What the agent says it is doing, from its heartbeat. The coordinator strips
-- control characters before it stores the text.
ALTER TABLE sessions ADD COLUMN activity text;
ALTER TABLE sessions ADD CONSTRAINT sessions_activity_length CHECK (char_length(activity) <= 120);

-- Edit hooks block when the coordinator is unreachable unless the project
-- opts out. Leads change it through the API, so zentri_app may update this
-- one column.
ALTER TABLE projects ADD COLUMN edits_fail_open boolean NOT NULL DEFAULT false;
GRANT UPDATE (edits_fail_open) ON projects TO zentri_app;

-- +goose Down

REVOKE UPDATE (edits_fail_open) ON projects FROM zentri_app;
ALTER TABLE projects DROP COLUMN edits_fail_open;
ALTER TABLE sessions DROP COLUMN activity;
DELETE FROM notices WHERE kind IN ('unclaimed_edit', 'note');
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher'));
DROP INDEX notices_undelivered_idx;
DROP INDEX notices_dedup_idx;
ALTER TABLE notices DROP COLUMN count;
ALTER TABLE notices DROP COLUMN dedup_key;
ALTER TABLE notices DROP COLUMN delivered_at;
