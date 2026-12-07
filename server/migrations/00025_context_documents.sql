-- SPDX-License-Identifier: Apache-2.0
--
-- M9 slice F1: the curated knowledge base.
-- Design: docs/adr/0024-curated-knowledge-base.md.
--
-- zentri_search_context ranks four sources of one project in one query:
-- accepted decisions, answered questions, the latest PRD of each intent,
-- and documents a person added with zt context add. The first three stay
-- where they are. Only the documents are new rows, and nothing is copied
-- into a separate index.
--
-- A PRD revision now carries an embedding like a decision, so PRDs rank by
-- meaning beside the other sources. Revisions written before this
-- migration have none and rank by trigrams.
--
-- A removed document keeps its row, author and title for the audit trail,
-- but loses its body and embedding, because zentri_app never deletes.

-- +goose Up

ALTER TABLE prd_revisions ADD COLUMN embedding vector(768);
ALTER TABLE prd_revisions ADD COLUMN embedding_model text;
ALTER TABLE prd_revisions ADD CONSTRAINT prd_revisions_embedding_has_model
  CHECK (embedding IS NULL OR embedding_model IS NOT NULL);

CREATE TABLE context_documents (
  id              uuid PRIMARY KEY,
  org_id          uuid NOT NULL REFERENCES orgs (id),
  project_id      uuid NOT NULL REFERENCES projects (id),
  author_id       uuid NOT NULL REFERENCES users (id),
  title           text NOT NULL,
  body            text NOT NULL,
  -- True when the secret scan replaced anything in the title or body.
  redacted        boolean NOT NULL,
  embedding       vector(768),
  embedding_model text,
  created_at      timestamptz NOT NULL,
  removed_at      timestamptz,
  removed_by      uuid REFERENCES users (id),
  CONSTRAINT context_documents_title_length CHECK (length(title) BETWEEN 1 AND 200),
  -- 64 KiB, the coordinator's limit; the database refuses more as a backstop.
  CONSTRAINT context_documents_body_size CHECK (octet_length(body) <= 65536),
  CONSTRAINT context_documents_embedding_has_model CHECK (embedding IS NULL OR embedding_model IS NOT NULL),
  CONSTRAINT context_documents_removed_shape CHECK (
    (removed_at IS NULL AND removed_by IS NULL AND body <> '')
    OR (removed_at IS NOT NULL AND removed_by IS NOT NULL AND body = '' AND embedding IS NULL AND embedding_model IS NULL))
);
CREATE INDEX context_documents_project_idx ON context_documents (project_id, created_at DESC, id DESC)
  WHERE removed_at IS NULL;

GRANT SELECT, INSERT ON context_documents TO zentri_app;
GRANT UPDATE (body, embedding, embedding_model, removed_at, removed_by) ON context_documents TO zentri_app;

-- +goose Down
-- Development only.

REVOKE ALL ON context_documents FROM zentri_app;
DROP TABLE context_documents;
ALTER TABLE prd_revisions DROP CONSTRAINT prd_revisions_embedding_has_model;
ALTER TABLE prd_revisions DROP COLUMN embedding_model;
ALTER TABLE prd_revisions DROP COLUMN embedding;
