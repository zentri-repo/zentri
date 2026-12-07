// SPDX-License-Identifier: Apache-2.0

package kb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/secretscan"
	"zentri.dev/zentri/server/internal/store"
)

func unprocessable(format string, a ...any) error {
	return apperr.Unprocessable(fmt.Sprintf(format, a...))
}

// check validates a document and redacts secrets from it. The redacted
// text is all that is stored or sent to the embedder.
func check(in Input) (title, body string, redacted []string, err error) {
	switch {
	case len(in.Title) == 0 || len(in.Title) > MaxTitleBytes || !text(in.Title) || strings.ContainsAny(in.Title, "\r\n"):
		return "", "", nil, unprocessable("title must be one line of 1 to %d bytes", MaxTitleBytes)
	case len(in.Body) == 0 || len(in.Body) > MaxBodyBytes || !text(in.Body):
		return "", "", nil, unprocessable("body must be 1 to %d bytes of UTF-8 text that is not blank", MaxBodyBytes)
	}
	title, k1 := secretscan.Redact(in.Title)
	body, k2 := secretscan.Redact(in.Body)
	redacted = append(k1, k2...)
	slices.Sort(redacted)
	redacted = slices.Compact(redacted)
	// A redaction marker can be longer than the secret it replaces.
	if len(title) > MaxTitleBytes || len(body) > MaxBodyBytes {
		return "", "", nil, unprocessable("the document is too long once its secrets are redacted; shorten it")
	}
	return title, body, redacted, nil
}

// Add stores a document in projectID as caller, already authorized for
// context.add. The title and body are redacted before they are stored or
// embedded. An embedder failure stores the document without an embedding,
// so it ranks by trigrams. It is 409 too_many_documents at MaxDocuments.
func (s *Service) Add(ctx context.Context, caller auth.Principal, orgID, projectID uuid.UUID, in Input) (Document, error) {
	title, body, redacted, err := check(in)
	if err != nil {
		return Document{}, err
	}
	if caller.UserID == uuid.Nil {
		return Document{}, apperr.Forbidden()
	}
	// The embedding runs before the transaction, so the model call holds
	// no lock.
	var vec, model *string
	if v, m, err := s.intents.EmbedText(ctx, title+"\n"+head(body, RankRunes)); err != nil {
		s.log.WarnContext(ctx, "kb: document embedding failed; trigram search only", "project_id", projectID, "err", err)
	} else {
		vec, model = &v, &m
	}

	id := store.NewID()
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int4, hashtext($2::text))`, lockNamespace, projectID.String()); err != nil {
			return fmt.Errorf("kb: lock: %w", err)
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM context_documents WHERE project_id = $1 AND removed_at IS NULL`,
			projectID).Scan(&n); err != nil {
			return fmt.Errorf("kb: count: %w", err)
		}
		if n >= MaxDocuments {
			return apperr.Conflict("too_many_documents", fmt.Sprintf(
				"the project holds %d documents, the most it may; remove one with zt context remove first", MaxDocuments))
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO context_documents (id, org_id, project_id, author_id, title, body, redacted,
			                               embedding, embedding_model, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::text::vector, $9, $10)`,
			id, orgID, projectID, caller.UserID, title, body, len(redacted) > 0, vec, model, now); err != nil {
			return fmt.Errorf("kb: insert: %w", err)
		}
		// The audit row holds sizes and secret kinds, never the text.
		detail := map[string]any{"title_bytes": len(title), "body_bytes": len(body), "embedded": vec != nil}
		if len(redacted) > 0 {
			detail["redacted"] = redacted
		}
		if _, err := audit.Append(ctx, tx, audit.Entry{At: now, Actor: caller.Actor(), Action: "context.add",
			ProjectID: &projectID, TargetKind: "context_document", TargetID: id.String(), Detail: detail}); err != nil {
			return fmt.Errorf("kb: audit: %w", err)
		}
		return nil
	})
	if err != nil {
		return Document{}, err
	}
	return s.Get(ctx, projectID, id)
}

const selectDocument = `
	SELECT c.id, c.org_id, c.project_id, c.title, octet_length(c.body), c.author_id, u.handle, c.redacted,
	       c.embedding IS NOT NULL, c.created_at`

func scanDocument(row pgx.Row, extra ...any) (Document, error) {
	var d Document
	err := row.Scan(append([]any{&d.ID, &d.OrgID, &d.ProjectID, &d.Title, &d.Bytes, &d.Author.ID, &d.Author.Handle,
		&d.Redacted, &d.Embedded, &d.CreatedAt}, extra...)...)
	return d, err
}

// List returns projectID's live documents, newest first, without bodies.
func (s *Service) List(ctx context.Context, projectID uuid.UUID) ([]Document, error) {
	rows, err := s.db.Query(ctx, selectDocument+`
		FROM context_documents c JOIN users u ON u.id = c.author_id
		WHERE c.project_id = $1 AND c.removed_at IS NULL
		ORDER BY c.created_at DESC, c.id DESC LIMIT $2`, projectID, MaxDocuments)
	if err != nil {
		return nil, fmt.Errorf("kb: list: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Document, error) { return scanDocument(r) })
	if err != nil {
		return nil, fmt.Errorf("kb: list: %w", err)
	}
	if out == nil {
		out = []Document{}
	}
	return out, nil
}

// Get returns a live document of projectID with its body. It is 404 for a
// removed document or one in another project.
func (s *Service) Get(ctx context.Context, projectID, id uuid.UUID) (Document, error) {
	var body string
	d, err := scanDocument(s.db.QueryRow(ctx, selectDocument+`, c.body
		FROM context_documents c JOIN users u ON u.id = c.author_id
		WHERE c.id = $1 AND c.project_id = $2 AND c.removed_at IS NULL`, id, projectID), &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, apperr.NotFound("document")
	}
	if err != nil {
		return Document{}, fmt.Errorf("kb: get: %w", err)
	}
	d.Body = body
	return d, nil
}

// Remove takes d out of the knowledge base as caller, already authorized
// for context.remove on d. The row keeps its title and author for the
// audit trail and loses its body and embedding. It is 404 when another
// call removed it first.
func (s *Service) Remove(ctx context.Context, caller auth.Principal, d Document) error {
	if caller.UserID == uuid.Nil {
		return apperr.Forbidden()
	}
	return store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		tag, err := tx.Exec(ctx, `
			UPDATE context_documents
			SET body = '', embedding = NULL, embedding_model = NULL, removed_at = $3, removed_by = $4
			WHERE id = $1 AND project_id = $2 AND removed_at IS NULL`, d.ID, d.ProjectID, now, caller.UserID)
		if err != nil {
			return fmt.Errorf("kb: remove: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("document")
		}
		detail := map[string]any{"author_id": d.Author.ID.String(), "body_bytes": d.Bytes}
		if _, err := audit.Append(ctx, tx, audit.Entry{At: now, Actor: caller.Actor(), Action: "context.remove",
			ProjectID: &d.ProjectID, TargetKind: "context_document", TargetID: d.ID.String(), Detail: detail}); err != nil {
			return fmt.Errorf("kb: audit: %w", err)
		}
		return nil
	})
}
