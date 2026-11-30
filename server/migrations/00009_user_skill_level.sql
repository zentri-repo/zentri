-- SPDX-License-Identifier: Apache-2.0
--
-- zt users set-skill. Design: docs/adr/0009-questions-decisions-approvals.md
--
-- An admin, or the user for themself, sets users.skill_level through
-- PUT /v1/users/{user_id}/skill-level, so zentri_app may update this one
-- column of users.

-- +goose Up

GRANT UPDATE (skill_level) ON users TO zentri_app;

-- +goose Down

REVOKE UPDATE (skill_level) ON users FROM zentri_app;
