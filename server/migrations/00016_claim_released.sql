-- SPDX-License-Identifier: Apache-2.0
--
-- claim_released tells a session that a path it was refused, or edited
-- while another session held it, is free again. The kind lives only in the
-- notices check constraint.

-- +goose Up

ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked', 'question_asked', 'question_escalated', 'question_answered', 'question_expired', 'decision_pending', 'decision_decided', 'claim_released'));

-- +goose Down
-- Development only.

DELETE FROM notices WHERE kind = 'claim_released';
ALTER TABLE notices DROP CONSTRAINT notices_kind_check;
ALTER TABLE notices ADD CONSTRAINT notices_kind_check CHECK (kind IN ('claim_conflict', 'intent_escalated', 'intent_watcher', 'unclaimed_edit', 'note', 'overlap_symbol', 'overlap_plan', 'symbol_near_duplicate', 'intent_unblocked', 'question_asked', 'question_escalated', 'question_answered', 'question_expired', 'decision_pending', 'decision_decided'));
