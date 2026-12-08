-- SPDX-License-Identifier: Apache-2.0
--
-- M9 slice D: the Slack Dispatch button.
-- Design: docs/adr/0019-factory-runner.md, "Slack Dispatch as built".
--
-- intent_queued tells a lead that a linked Slack user's request is queued
-- in a project a runner serves, so the bot can offer a Dispatch button.

-- +goose Up
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked', 'question_asked', 'question_escalated', 'question_answered', 'question_expired', 'decision_pending', 'decision_decided', 'claim_released', 'dispatch_expired', 'run_lost', 'run_finished', 'run_pr_opened', 'intent_queued'));

-- +goose Down
-- Development only.

DELETE FROM notices WHERE kind = 'intent_queued';
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked', 'question_asked', 'question_escalated', 'question_answered', 'question_expired', 'decision_pending', 'decision_decided', 'claim_released', 'dispatch_expired', 'run_lost', 'run_finished', 'run_pr_opened'));
