-- SPDX-License-Identifier: Apache-2.0
--
-- M8 slice D: doc text as a second signal for symbol_near_duplicate.
-- Design: docs/adr/0017-doc-text-near-duplicate-symbols.md
--
-- symbol_doc_embeddings keeps one vector per doc text, project, and doc
-- model, so a symbol that every snapshot of a session repeats is embedded
-- once. doc_key is the SHA-256 of the capped text the model read, and the
-- vector matches only vectors of the same model. The table holds no doc
-- text: session_symbols.doc already holds it, redacted by the secret scan.
-- Like session_symbols, the table is insert-only and is never pruned.
--
-- session_symbols.doc_key names the vector of a symbol's doc. It is NULL
-- when the doc is too short to take part, and on every row stored before
-- this migration, so old snapshots match by name alone.

-- +goose Up

CREATE TABLE symbol_doc_embeddings (
  project_id uuid NOT NULL REFERENCES projects (id),
  model      text NOT NULL,
  doc_key    bytea NOT NULL,
  embedding  vector(768) NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (project_id, model, doc_key),
  CONSTRAINT symbol_doc_embeddings_doc_key_length CHECK (octet_length(doc_key) = 32)
);

ALTER TABLE session_symbols ADD COLUMN doc_key bytea;
ALTER TABLE session_symbols ADD CONSTRAINT session_symbols_doc_key_length CHECK (octet_length(doc_key) = 32);

GRANT SELECT, INSERT ON symbol_doc_embeddings TO zentri_app;

-- +goose Down
-- Development only.

REVOKE ALL ON symbol_doc_embeddings FROM zentri_app;
DROP TABLE symbol_doc_embeddings;
ALTER TABLE session_symbols DROP CONSTRAINT session_symbols_doc_key_length;
ALTER TABLE session_symbols DROP COLUMN doc_key;
