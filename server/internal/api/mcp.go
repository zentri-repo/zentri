// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
)

// serveMCP answers POST /mcp (ADR-0007 section 1). It runs the checks a
// token route runs before the SDK sees the request. A cross-site browser
// request gets 403, a missing or bad token 401, a token other than a
// session token 403, and a busy token 429. Each tool then authorizes its
// own actions.
func (s *Server) serveMCP() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := requestInfo(r)
		if err := s.mcpOrigin.Check(r); err != nil {
			s.writeError(w, info, apperr.Forbidden())
			return
		}
		if r.ContentLength > MaxBodyBytes {
			s.writeError(w, info, apperr.TooLarge())
			return
		}
		p, err := s.authenticate(r, auth.MCPConnect)
		if err != nil {
			s.writeError(w, info, err)
			return
		}
		if p.Via != auth.ViaDirect {
			// MCP is for agent sessions. The Slack bot never reaches it.
			s.writeError(w, info, apperr.Forbidden())
			return
		}
		own := auth.Resource{OrgID: p.OrgID, ProjectID: p.ProjectID, SessionID: p.SessionID}
		if auth.Authorize(p, auth.MCPConnect, own) == auth.Deny {
			s.writeError(w, info, apperr.Forbidden())
			return
		}
		s.mcp.Serve(w, r, p)
	})
}
