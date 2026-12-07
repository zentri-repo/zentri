// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"log/slog"
	"net/http"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"zentri.dev/zentri/pkg/version"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/kb"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/plans"
	"zentri.dev/zentri/server/internal/prd"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/sessions"
)

// Instructions reach every client at initialize. Codex keeps only the first
// 512 characters, so they stay shorter and make sense alone (ADR-0007).
const Instructions = "Zentri coordinates sessions that share a repo. " +
	"Hooks claim each file before you edit it. " +
	"A denial means another session holds the file, so do not write it another way, such as from a shell. " +
	"Read and ack the notices at the end of tool results with zentri_check_inbox. " +
	"Use zentri_claim_file without hooks, or to claim files up front. " +
	"Ask a person with zentri_ask instead of guessing, and record design choices with zentri_propose_decision. " +
	"If your agent has the zentri-prd and zentri-adr skills, follow them."

// Deps are the services the tools call.
type Deps struct {
	Sessions *sessions.Service
	Claims   *claims.Service
	Notices  *notices.Service
	Intents  *intents.Service
	Plans    *plans.Service
	// Questions, Decisions, and PRD serve the ADR-0009 tools.
	Questions *questions.Service
	Decisions *decisions.Service
	PRD       *prd.Service
	// Context serves zentri_search_context (ADR-0024).
	Context *kb.Service
	Log     *slog.Logger
	// MaxBodyBytes bounds a request body. Zero keeps the SDK's default.
	MaxBodyBytes int64
}

// Handler serves stateless MCP over HTTP (ADR-0007 section 1).
type Handler struct {
	d      Deps
	sdkLog *slog.Logger
	cache  *sdk.SchemaCache
	http   *sdk.StreamableHTTPHandler
}

type serverKey struct{}

// NewHandler builds the handler. It panics when a tool definition is
// invalid, which a unit test catches.
func NewHandler(d Deps) *Handler {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	h := &Handler{d: d, sdkLog: slog.New(warnOnly{d.Log.Handler()}), cache: sdk.NewSchemaCache()}
	// Resolve every input schema now, so requests only read the cache.
	h.server(auth.Principal{})
	h.http = sdk.NewStreamableHTTPHandler(func(r *http.Request) *sdk.Server {
		// Without a server from Serve the SDK answers 400, so a request
		// that skipped authentication reaches no tool.
		s, _ := r.Context().Value(serverKey{}).(*sdk.Server)
		return s
	}, &sdk.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		Logger:              h.sdkLog,
		MaxRequestBodyBytes: d.MaxBodyBytes,
	})
	return h
}

// Serve answers one MCP request as p. The caller has authenticated p as a
// session token and authorized auth.MCPConnect.
func (h *Handler) Serve(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	ctx := context.WithValue(r.Context(), serverKey{}, h.server(p))
	h.http.ServeHTTP(w, r.WithContext(ctx))
}

// server builds the tool server for one principal. The principal is bound
// here rather than read from the request, so every tool acts as p.
func (h *Handler) server(p auth.Principal) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "zentri", Version: version.Version}, &sdk.ServerOptions{
		Instructions: Instructions,
		Logger:       h.sdkLog,
		SchemaCache:  h.cache,
	})
	for _, t := range tools {
		t.add(s, h.d, p)
	}
	return s
}

// warnOnly keeps the SDK's warnings and errors. Its info lines repeat for
// every stateless request and add nothing to the request log.
type warnOnly struct{ slog.Handler }

func (h warnOnly) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= slog.LevelWarn && h.Handler.Enabled(ctx, l)
}

func (h warnOnly) WithAttrs(as []slog.Attr) slog.Handler { return warnOnly{h.Handler.WithAttrs(as)} }
func (h warnOnly) WithGroup(name string) slog.Handler    { return warnOnly{h.Handler.WithGroup(name)} }
