-- SPDX-License-Identifier: Apache-2.0
--
-- M2.5 LLM judge. Design: docs/adr/0006-intent-pipeline.md

-- +goose Up

-- A project may pin the similarity at which the LLM judge reads a candidate.
-- NULL falls back to the embedder's default, like the other thresholds.
ALTER TABLE intent_thresholds ADD COLUMN judge_cosine double precision;

-- +goose Down

ALTER TABLE intent_thresholds DROP COLUMN judge_cosine;
