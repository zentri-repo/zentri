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
	// ScopeBudgetsReport lets CI report metric values for a commit, which
	// the auto-merge eligibility check compares with the project's budgets
	// (ADR-0022).
	ScopeBudgetsReport = "budgets:report"
	// ScopeRunsPR lets the GitHub App lease the pull requests of runner
	// runs and report what it opened (ADR-0019, D3).
	ScopeRunsPR = "runs:pr"
)

// IntegrationScopes lists the scopes an integration token may carry.
var IntegrationScopes = []string{ScopeSlackActAsVerifiedUser, ScopeChecksRead, ScopeMetricsRead, ScopeBudgetsReport, ScopeRunsPR}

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
	// RunnerID is set only for runner tokens (ADR-0019).
	RunnerID uuid.UUID
	Scopes   []string
	// TokenHash identifies the token to the rate limiter.
	TokenHash []byte
	// Via is ViaSlack for a linked Slack user acting through the bot. TokenID
	// and TokenHash are then the bot's integration token.
	Via Via
}

// Via is how a principal reached the coordinator.
type Via uint8

const (
	// ViaDirect is a caller that presented its own token.
	ViaDirect Via = iota
	// ViaSlack is a linked Slack user, named by the bot's integration token
	// and the Zentri-Slack-User header (ADR-0010 section 3).
	ViaSlack
	// ViaTrigger is a trigger registering an intent as its owner (ADR-0021).
	// It never passes Authorize, and its intents are always queued.
	ViaTrigger
	// ViaRetro is the coordinator registering a retro intent as the owner
	// of the session it reviews (ADR-0023, E2). It never passes Authorize,
	// and its intents are always queued.
	ViaRetro
)

// String is the name request logs carry: empty for a direct caller.
func (v Via) String() string {
	switch v {
	case ViaSlack:
		return "slack"
	case ViaTrigger:
		return "trigger"
	case ViaRetro:
		return "retro"
	}
	return ""
}

// Delegate returns the principal of the user linked to a Slack user, acting
// through the bot's integration principal. It carries the user's role now,
// with the scope a user token of that role would carry, and the bot's
// token, for logs and the rate limiter.
func Delegate(bot Principal, userID uuid.UUID, handle string, role domain.Role) Principal {
	return Principal{TokenID: bot.TokenID, Kind: domain.TokenUser, OrgID: bot.OrgID, UserID: userID, Handle: handle,
		Role: role, Scopes: []string{userScope(role)}, TokenHash: bot.TokenHash, Via: ViaSlack}
}

// HasScope reports whether the principal's token carries scope.
func (p Principal) HasScope(scope string) bool {
	return slices.Contains(p.Scopes, ScopeAll) || slices.Contains(p.Scopes, scope)
}

// Human reports whether the principal acts for a person directly (a user or
// admin token), as opposed to an agent session or an integration. A browser
// session is not one: it reaches only the actions that name it (ADR-0028).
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
	case domain.TokenRunner:
		id := p.RunnerID
		return audit.Actor{Kind: domain.ActorRunner, ID: &id}
	case domain.TokenAdmin:
		id := p.UserID
		return audit.Actor{Kind: domain.ActorAdmin, ID: &id}
	default:
		id := p.UserID
		return audit.Actor{Kind: domain.ActorUser, ID: &id}
	}
}
