// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"slices"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/domain"
)

// Scopes a session token carries (ADR-0003). It cannot approve, answer, or
// administer anything.
const (
	ScopeClaimsOwn        = "claims:own"
	ScopeNoticesOwn       = "notices:own"
	ScopePlanOwn          = "plan:own"
	ScopeQuestionsCreate  = "questions:create"
	ScopeDecisionsPropose = "decisions:propose"
	ScopePRDUpdate        = "prd:update"
	ScopeNotesPost        = "notes:post"
	ScopeSessionsRead     = "sessions:read"
	ScopeDiffRead         = "diff:read"
)

// SessionScopes is the full scope list of a session token.
var SessionScopes = []string{
	ScopeClaimsOwn, ScopeNoticesOwn, ScopePlanOwn, ScopeQuestionsCreate,
	ScopeDecisionsPropose, ScopePRDUpdate, ScopeNotesPost, ScopeSessionsRead, ScopeDiffRead,
}

// Integration token scopes. An admin picks exactly one.
const (
	ScopeSlackActAsVerifiedUser = "slack:act-as-verified-user"
	ScopeChecksRead             = "checks:read"
	// ScopeMetricsRead lets a scraper read /metrics when the coordinator
	// listens beyond loopback (ADR-0008).
	ScopeMetricsRead = "metrics:read"
)

// IntegrationScopes lists the scopes an integration token may carry.
var IntegrationScopes = []string{ScopeSlackActAsVerifiedUser, ScopeChecksRead, ScopeMetricsRead}

// ScopeAll is the scope of admin tokens.
const ScopeAll = "*"

// userScope records, on a user token, the role it was issued under. The
// rights a user token grants follow the owner's current role, so a demotion
// takes effect at once.
func userScope(r domain.Role) string { return "role:" + string(r) }

// Principal is an authenticated caller.
type Principal struct {
	TokenID uuid.UUID
	Kind    domain.TokenKind
	OrgID   uuid.UUID
	// UserID is the owning user. It is uuid.Nil for integration tokens.
	UserID uuid.UUID
	Handle string
	// Role is the owner's current role. Admin tokens always act as admin.
	// Session and integration principals have no role.
	Role domain.Role
	// SessionID and ProjectID are set only for session tokens.
	SessionID uuid.UUID
	ProjectID uuid.UUID
	Scopes    []string
	// TokenHash identifies the token to the rate limiter.
	TokenHash []byte
}

// HasScope reports whether the principal's token carries scope.
func (p Principal) HasScope(scope string) bool {
	return slices.Contains(p.Scopes, ScopeAll) || slices.Contains(p.Scopes, scope)
}

// Human reports whether the principal acts for a person directly (a user or
// admin token), as opposed to an agent session or an integration.
func (p Principal) Human() bool { return p.Kind == domain.TokenUser || p.Kind == domain.TokenAdmin }

// Actor is how the audit log names this principal.
func (p Principal) Actor() audit.Actor {
	switch p.Kind {
	case domain.TokenSession:
		id := p.SessionID
		return audit.Actor{Kind: domain.ActorSession, ID: &id}
	case domain.TokenIntegration:
		id := p.TokenID
		return audit.Actor{Kind: domain.ActorIntegration, ID: &id}
	case domain.TokenAdmin:
		id := p.UserID
		return audit.Actor{Kind: domain.ActorAdmin, ID: &id}
	default:
		id := p.UserID
		return audit.Actor{Kind: domain.ActorUser, ID: &id}
	}
}
