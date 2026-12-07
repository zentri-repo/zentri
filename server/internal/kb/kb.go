// SPDX-License-Identifier: Apache-2.0

// Package kb is a project's curated knowledge base (ADR-0024). It ranks
// four sources in one query: accepted decisions, answered questions, the
// latest PRD of each intent, and documents a person added. Only the
// documents live here. The other three stay in their own tables, so the
// knowledge base never holds a stale copy.
package kb

import (
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/store"
)

// Limits on a document, a project, and a search.
const (
	MaxTitleBytes = 200
	// MaxBodyBytes is 64 KiB: a long design note or runbook fits, a dump of
	// logs or a codebase does not. Ingesting larger sources is F2's bulk
	// ingestion, which splits them.
	MaxBodyBytes = 64 << 10
	// MaxDocuments bounds the live documents of one project, so one member
	// cannot fill the database: 1,000 full documents are 64 MiB.
	MaxDocuments = 1000
	// MaxQueryBytes, DefaultSearchLimit and MaxSearchLimit match decision
	// search.
	MaxQueryBytes      = 1 << 10
	DefaultSearchLimit = 10
	MaxSearchLimit     = 50
	// RankRunes is how much of a body ranks a source: the embedding input
	// and the trigram text. One vector per document is F1. Chunking is F2.
	RankRunes = 8 << 10
	// SnippetRunes caps a result's snippet.
	SnippetRunes = 300
)

// lockNamespace is the first key of the per-project add lock ("zkbd").
const lockNamespace int32 = 0x7a6b6264

// Kind is the source a result comes from.
type Kind string

// The sources.
const (
	KindDecision Kind = "decision"
	KindQuestion Kind = "question"
	KindPRD      Kind = "prd"
	KindDocument Kind = "document"
)

// Kinds lists every source, in the order a filter names them.
var Kinds = []Kind{KindDecision, KindQuestion, KindPRD, KindDocument}

// Valid reports whether k is a source.
func (k Kind) Valid() bool {
	for _, v := range Kinds {
		if k == v {
			return true
		}
	}
	return false
}

// UserRef names a user.
type UserRef struct {
	ID     uuid.UUID `json:"id"`
	Handle string    `json:"handle"`
}

// Document is a document a person added. Body is empty in a list.
type Document struct {
	ID        uuid.UUID `json:"id"`
	OrgID     uuid.UUID `json:"-"`
	ProjectID uuid.UUID `json:"project_id"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	// Bytes is the stored body's size, after redaction.
	Bytes    int     `json:"bytes"`
	Author   UserRef `json:"author"`
	Redacted bool    `json:"redacted"`
	// Embedded is false when the embedder failed at add, so the document
	// ranks by trigrams only.
	Embedded  bool      `json:"embedded"`
	CreatedAt time.Time `json:"created_at"`
}

// Resource is the document as an authorization resource. Its owner is the
// author, who may remove it.
func (d Document) Resource() auth.Resource {
	return auth.Resource{OrgID: d.OrgID, ProjectID: d.ProjectID, OwnerUserID: d.Author.ID}
}

// Input is a document to add.
type Input struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Result is one search hit. Author is set for documents only, the one
// source whose text a person wrote directly into the knowledge base.
type Result struct {
	Kind      Kind      `json:"kind"`
	ID        uuid.UUID `json:"id"`
	Title     string    `json:"title"`
	Snippet   string    `json:"snippet"`
	Score     float64   `json:"score"`
	Author    *UserRef  `json:"author,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// SearchQuery ranks a project's knowledge base.
type SearchQuery struct {
	Q string
	// Kinds defaults to every source.
	Kinds []Kind
	// Limit defaults to DefaultSearchLimit and is at most MaxSearchLimit.
	Limit int
}

// Service adds, lists, reads, removes, and searches.
type Service struct {
	db      store.DB
	clock   clock.Clock
	intents *intents.Service
	log     *slog.Logger
}

// NewService returns a knowledge base service. It embeds documents and
// queries with in's model. A nil log discards.
func NewService(db store.DB, c clock.Clock, in *intents.Service, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{db: db, clock: c, intents: in, log: log}
}

func text(s string) bool {
	return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 && strings.TrimSpace(s) != ""
}

// head is the first n runes of s.
func head(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}
