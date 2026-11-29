// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/domain"
)

// Action is something a principal asks to do. Every authenticated API route
// names exactly one action.
type Action string

// Actions, grouped by resource.
const (
	MeRead     Action = "me.read"
	ServerRead Action = "server.read"

	UsersCreate   Action = "users.create"
	UsersList     Action = "users.list"
	InvitesCreate Action = "invites.create"

	TokensList              Action = "tokens.list"
	TokensRevoke            Action = "tokens.revoke"
	IntegrationTokensCreate Action = "integration_tokens.create"

	ProjectsCreate Action = "projects.create"
	ProjectsList   Action = "projects.list"
	ProjectsRead   Action = "projects.read"
	ProjectsUpdate Action = "projects.update"

	SessionsCreate     Action = "sessions.create"
	SessionsList       Action = "sessions.list"
	SessionsRead       Action = "sessions.read"
	SessionsTransition Action = "sessions.transition"
	SessionsHeartbeat  Action = "sessions.heartbeat"
	SessionRefresh     Action = "session.refresh"

	ClaimsCreate      Action = "claims.create"
	ClaimsRelease     Action = "claims.release"
	ClaimsList        Action = "claims.list"
	ProjectClaimsList Action = "project_claims.list"
	NoticesList       Action = "notices.list"
	NoticesAck        Action = "notices.ack"
	NotesPost         Action = "notes.post"
	PlansSubmit       Action = "plans.submit"
	SnapshotsCreate   Action = "snapshots.create"
	SessionDiffRead   Action = "session_diff.read"

	IntentsCheck           Action = "intents.check"
	IntentsCreate          Action = "intents.create"
	IntentsList            Action = "intents.list"
	IntentsRead            Action = "intents.read"
	IntentsTransition      Action = "intents.transition"
	IntentsStart           Action = "intents.start"
	IntentThresholdsRead   Action = "intent_thresholds.read"
	IntentThresholdsUpdate Action = "intent_thresholds.update"
	UserNoticesList        Action = "user_notices.list"
	UserNoticesAck         Action = "user_notices.ack"

	MCPConnect Action = "mcp.connect"

	MergeCheckRun Action = "merge_check.run"

	MetricsRead Action = "metrics.read"
)

// Resource is what an action touches. Zero IDs mean "not applicable".
type Resource struct {
	// OrgID is the org that owns the resource. Every rule requires it to
	// equal the principal's org.
	OrgID uuid.UUID
	// ProjectID is the project the resource belongs to.
	ProjectID uuid.UUID
	// SessionID is the session the resource belongs to.
	SessionID uuid.UUID
	// OwnerUserID is the user who owns the resource: a session's owner, or a
	// token's owner.
	OwnerUserID uuid.UUID
}

// Grant is the outcome of a decision.
type Grant int

// Grants, from least to most.
const (
	// Deny refuses the action.
	Deny Grant = iota
	// Summary allows the action but the response leaves out private fields.
	// Sessions read other sessions this way (ADR-0003).
	Summary
	// Full allows the action with the whole response.
	Full
)

// rule grants some access, or Deny.
type rule func(p Principal, r Resource) Grant

// rules is the single authorization table (ADR-0003). Each action lists the
// rules that may allow it, and the strongest grant wins. An action missing
// from this table is denied to everyone.
var rules = map[Action][]rule{
	MeRead: {anyPrincipal},
	// The coordinator's version and embedder, for zt doctor (ADR-0008). Agents
	// and integrations have no use for them.
	ServerRead: {human},

	UsersCreate:   {role(domain.RoleAdmin)},
	UsersList:     {role(domain.RoleLead)},
	InvitesCreate: {role(domain.RoleAdmin)},

	TokensList:              {human},
	TokensRevoke:            {resourceOwner, role(domain.RoleAdmin)},
	IntegrationTokensCreate: {role(domain.RoleAdmin)},

	ProjectsCreate: {role(domain.RoleLead)},
	ProjectsList:   {role(domain.RoleViewer)},
	ProjectsRead:   {role(domain.RoleViewer), sessionInProject("", Full)},
	ProjectsUpdate: {role(domain.RoleLead)},

	SessionsCreate:     {role(domain.RoleEngineer)},
	SessionsList:       {role(domain.RoleViewer), sessionInProject(ScopeSessionsRead, Summary)},
	SessionsRead:       {role(domain.RoleViewer), ownSession(""), sessionInProject(ScopeSessionsRead, Summary)},
	SessionsTransition: {ownSession(""), resourceOwner, role(domain.RoleAdmin)},
	SessionsHeartbeat:  {ownSession(""), resourceOwner},
	SessionRefresh:     {ownSession("")},

	ClaimsCreate:      {ownSession(ScopeClaimsOwn)},
	ClaimsRelease:     {ownSession(ScopeClaimsOwn), resourceOwner, role(domain.RoleAdmin)},
	ClaimsList:        {role(domain.RoleViewer), ownSession(ScopeClaimsOwn), sessionInProject(ScopeSessionsRead, Summary)},
	ProjectClaimsList: {role(domain.RoleViewer), sessionInProject(ScopeSessionsRead, Summary)},
	NoticesList:       {ownSession(ScopeNoticesOwn), resourceOwner, role(domain.RoleAdmin)},
	NoticesAck:        {ownSession(ScopeNoticesOwn), resourceOwner},
	NotesPost:         {ownSession(ScopeNotesPost)},
	PlansSubmit:       {ownSession(ScopePlanOwn)},
	SnapshotsCreate:   {ownSession(ScopePlanOwn)},
	SessionDiffRead:   {role(domain.RoleViewer), sessionInProject(ScopeDiffRead, Full)},

	// A requester may check and register, but the intents service registers
	// a requester's intent only as queued (ADR-0006).
	IntentsCheck:  {role(domain.RoleRequester)},
	IntentsCreate: {role(domain.RoleRequester)},
	IntentsList:   {role(domain.RoleViewer), sessionInProject(ScopeSessionsRead, Summary)},
	// Full shows the decrypted raw prompt, so only its owner and admins get it.
	IntentsRead:       {resourceOwner, role(domain.RoleAdmin), roleAt(domain.RoleViewer, Summary), sessionInProject(ScopeSessionsRead, Summary)},
	IntentsTransition: {resourceOwner, role(domain.RoleLead)},
	// Starting a queued intent creates a session, so its owner needs the
	// role sessions.create needs.
	IntentsStart:           {all(resourceOwner, role(domain.RoleEngineer)), role(domain.RoleLead)},
	IntentThresholdsRead:   {role(domain.RoleViewer)},
	IntentThresholdsUpdate: {role(domain.RoleLead)},
	UserNoticesList:        {human},
	UserNoticesAck:         {human},

	// The MCP endpoint serves session tokens only. Its resource is always
	// the caller's own session, and each tool then authorizes its own
	// actions (ADR-0007).
	MCPConnect: {ownSession("")},

	// The merge check reads state and writes nothing. A session token is
	// refused, so an agent cannot probe its own gate (ADR-0008).
	MergeCheckRun: {role(domain.RoleViewer), integration(ScopeChecksRead)},

	// /metrics asks for a token only when the coordinator listens beyond
	// loopback (ADR-0008). Its resource is the caller's own org.
	MetricsRead: {role(domain.RoleAdmin), integration(ScopeMetricsRead)},
}

// Actions lists every action in the table, for tests and route checks.
func Actions() []Action {
	out := make([]Action, 0, len(rules))
	for a := range rules {
		out = append(out, a)
	}
	return out
}

// Authorize decides whether p may perform a on r. It is the only place that
// makes this decision.
func Authorize(p Principal, a Action, r Resource) Grant {
	if p.OrgID == uuid.Nil || r.OrgID != p.OrgID {
		return Deny
	}
	best := Deny
	for _, allow := range rules[a] {
		if g := allow(p, r); g > best {
			best = g
		}
	}
	return best
}

func anyPrincipal(Principal, Resource) Grant { return Full }

func human(p Principal, _ Resource) Grant {
	if p.Human() {
		return Full
	}
	return Deny
}

// role allows a human principal whose role is at least floor.
func role(floor domain.Role) rule {
	return func(p Principal, _ Resource) Grant {
		if p.Human() && p.Role.AtLeast(floor) {
			return Full
		}
		return Deny
	}
}

// roleAt is role with a weaker grant.
func roleAt(floor domain.Role, g Grant) rule {
	full := role(floor)
	return func(p Principal, r Resource) Grant {
		if full(p, r) == Full {
			return g
		}
		return Deny
	}
}

// all allows only what every one of rules allows, at the weakest of their
// grants.
func all(rules ...rule) rule {
	return func(p Principal, r Resource) Grant {
		g := Full
		for _, allow := range rules {
			g = min(g, allow(p, r))
		}
		return g
	}
}

// resourceOwner allows the human who owns the resource.
func resourceOwner(p Principal, r Resource) Grant {
	if p.Human() && r.OwnerUserID != uuid.Nil && p.UserID == r.OwnerUserID {
		return Full
	}
	return Deny
}

// ownSession allows a session token acting on its own session. A non-empty
// scope must also be on the token.
func ownSession(scope string) rule {
	return func(p Principal, r Resource) Grant {
		if p.Kind != domain.TokenSession || r.SessionID == uuid.Nil || p.SessionID != r.SessionID {
			return Deny
		}
		if scope != "" && !p.HasScope(scope) {
			return Deny
		}
		return Full
	}
}

// integration allows an integration token that carries scope.
func integration(scope string) rule {
	return func(p Principal, _ Resource) Grant {
		if p.Kind == domain.TokenIntegration && p.HasScope(scope) {
			return Full
		}
		return Deny
	}
}

// sessionInProject allows a session token to act on resources of its own
// project, at the given grant.
func sessionInProject(scope string, g Grant) rule {
	return func(p Principal, r Resource) Grant {
		if p.Kind != domain.TokenSession || r.ProjectID == uuid.Nil || p.ProjectID != r.ProjectID {
			return Deny
		}
		if scope != "" && !p.HasScope(scope) {
			return Deny
		}
		return g
	}
}
