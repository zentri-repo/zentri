-- SPDX-License-Identifier: Apache-2.0
--
-- M9 slice E1: the skill version each session ran.
-- Design: docs/adr/0023-workflow-skills-and-retro.md.
--
-- The CLI sends the version of the kit's skills at register or queued
-- start; a factory runner sends it at finish. It is the lowercase hex of
-- the first 12 bytes of a SHA-256 over the skill set. NULL means unknown:
-- a session from an older client, a session with no kit skills, or one
-- created before this migration. zt stats groups sessions by it.

-- +goose Up

ALTER TABLE sessions ADD COLUMN skills_version text
  CONSTRAINT sessions_skills_version_format CHECK (skills_version IS NULL OR skills_version ~ '^[0-9a-f]{24}$');

-- +goose Down
-- Development only.

ALTER TABLE sessions DROP COLUMN skills_version;
