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
	UsersSkillSet Action = "users.skill.set"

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
	SessionReportRead Action = "session_report.read"
	SessionRetroRead  Action = "session_retro.read"
	// SessionContextRead reads what went into a session from the knowledge
	// base (ADR-0024, F2).
	SessionContextRead Action = "session_context.read"

	IntentsCheck           Action = "intents.check"
	IntentsCreate          Action = "intents.create"
	IntentsList            Action = "intents.list"
	IntentsRead            Action = "intents.read"
	IntentsTransition      Action = "intents.transition"
	IntentsStart           Action = "intents.start"
	IntentThresholdsRead   Action = "intent_thresholds.read"
	IntentThresholdsUpdate Action = "intent_thresholds.update"
	RouterRead             Action = "router.read"
	TriggersCreate         Action = "triggers.create"
	TriggersList           Action = "triggers.list"
	TriggersRead           Action = "triggers.read"
	TriggersUpdate         Action = "triggers.update"
	TriggersDelete         Action = "triggers.delete"
	RouterUpdate           Action = "router.update"
	UserNoticesList        Action = "user_notices.list"
	UserNoticesAck         Action = "user_notices.ack"

	MCPConnect Action = "mcp.connect"

	MergeCheckRun Action = "merge_check.run"

	AutomergeRead   Action = "automerge.read"
	AutomergeUpdate Action = "automerge.update"
	AutomergeCheck  Action = "automerge.check"
	BudgetsReport   Action = "budgets.report"

	QuestionsCreate  Action = "questions.create"
	QuestionsRead    Action = "questions.read"
	QuestionsList    Action = "questions.list"
	QuestionsAnswer  Action = "questions.answer"
	DecisionsPropose Action = "decisions.propose"
	DecisionsList    Action = "decisions.list"
	DecisionsRead    Action = "decisions.read"
	DecisionsReview  Action = "decisions.review"
	PRDUpdate        Action = "prd.update"
	PRDRead          Action = "prd.read"
	StatsRead        Action = "stats.read"

	// The curated knowledge base (ADR-0024).
	ContextSearch Action = "context.search"
	ContextList   Action = "context.list"
	ContextRead   Action = "context.read"
	ContextAdd    Action = "context.add"
	ContextRemove Action = "context.remove"

	MetricsRead Action = "metrics.read"

	SlackLinkCodeCreate    Action = "slack.link_code.create"
	SlackLinkCodeCreateFor Action = "slack.link_code.create_for"
	SlackLinkRead          Action = "slack.link.read"
	SlackUnlink            Action = "slack.unlink"
	SlackUnlinkFor         Action = "slack.unlink_for"
	SlackLinkCreate        Action = "slack.link.create"
	SlackDeliveriesLease   Action = "slack.deliveries.lease"
	SlackDeliveriesAck     Action = "slack.deliveries.ack"
	SlackTriggerMessage    Action = "slack.trigger_message"

	// The factory runner (ADR-0019).
	RunnersCreate          Action = "runners.create"
	RunnersList            Action = "runners.list"
	RunnersDelete          Action = "runners.delete"
	RunnerLease            Action = "runners.lease"
	RunnerHeartbeat        Action = "runners.heartbeat"
	RunnerReport           Action = "runners.report"
	RunnerProvidersReport  Action = "runners.providers.report"
	RunPullRequestsLease   Action = "run_pull_requests.lease"
	RunPullRequestsAck     Action = "run_pull_requests.ack"
	RunPullRequestsEvent   Action = "run_pull_requests.event"
	RunnerMappingSet       Action = "runners.mapping.set"
	IntentsDispatch        Action = "intents.dispatch"
	DispatchSettingsRead   Action = "dispatch_settings.read"
	DispatchSettingsUpdate Action = "dispatch_settings.update"

	LicenseInstall Action = "license.install"
	LicenseRead    Action = "license.read"

	// The browser pages (ADR-0028).
	JoinRead       Action = "join.read"
	JoinDecide     Action = "join.decide"
	BrowserSignOut Action = "browser.sign_out"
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
	// token's owner. For a decision it is the proposer, the owner of the
	// session that proposed it.
	OwnerUserID uuid.UUID
	// RunnerID is the runner the resource belongs to (ADR-0019).
	RunnerID uuid.UUID
	// Floor is the lowest role that may act on the resource, for resources
	// that name one: a question's answer floor. Rules that read it deny
	// when it is empty.
	Floor domain.Role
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
	// A runner token does only its four things (ADR-0019), and a browser
	// session only what the pages do (ADR-0028), so neither reads /v1/me.
	MeRead: {apiCaller},
	// The coordinator's version and embedder, for zt doctor (ADR-0008). Agents
	// and integrations have no use for them.
	ServerRead: {human},

	UsersCreate:   {role(domain.RoleAdmin)},
	UsersList:     {role(domain.RoleLead)},
	InvitesCreate: {role(domain.RoleAdmin)},
	// A person sets their own skill level, and an admin sets anyone's.
	UsersSkillSet: {resourceOwner, role(domain.RoleAdmin)},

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
	// The report holds the session's questions and answers, so a peer
	// session does not read it. The session itself may, to preview its
	// pull request body (ADR-0020).
	SessionReportRead: {role(domain.RoleViewer), ownSession("")},
	// The retro digest quotes the session's questions and answers, so
	// only its owner and the leads read it (ADR-0023, E2).
	SessionRetroRead: {resourceOwner, role(domain.RoleLead)},
	// What went into a session names titles from its project's knowledge
	// base, which every viewer reads. A peer session does not see what
	// another session read; the session itself may (ADR-0024, F2).
	SessionContextRead: {role(domain.RoleViewer), ownSession("")},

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
	IntentsStart: {all(resourceOwner, role(domain.RoleEngineer)), role(domain.RoleLead)},
	// Dispatching approves a queued intent for a runner, which then starts
	// it, so it takes the rule intents.start takes (ADR-0019).
	IntentsDispatch:        {all(resourceOwner, role(domain.RoleEngineer)), role(domain.RoleLead)},
	IntentThresholdsRead:   {role(domain.RoleViewer)},
	IntentThresholdsUpdate: {role(domain.RoleLead)},
	RouterRead:             {role(domain.RoleViewer)},
	RouterUpdate:           {role(domain.RoleLead)},
	// A lead defines triggers, which register intents as their owner
	// (ADR-0021). Reading one shows no secret, so a viewer may.
	TriggersCreate: {role(domain.RoleLead)},
	TriggersList:   {role(domain.RoleViewer)},
	TriggersRead:   {role(domain.RoleViewer)},
	TriggersUpdate: {role(domain.RoleLead)},
	TriggersDelete: {role(domain.RoleLead)},
	// An admin registers runners. A runner token acts only for its own
	// runner, and only on these four (ADR-0019). Anyone who may run an
	// agent maps their own provider on a runner.
	RunnersCreate:          {role(domain.RoleAdmin)},
	RunnersList:            {role(domain.RoleViewer)},
	RunnersDelete:          {role(domain.RoleAdmin)},
	RunnerLease:            {ownRunner},
	RunnerHeartbeat:        {ownRunner},
	RunnerReport:           {ownRunner},
	RunnerProvidersReport:  {ownRunner},
	RunPullRequestsLease:   {integration(ScopeRunsPR)},
	RunPullRequestsAck:     {integration(ScopeRunsPR)},
	RunPullRequestsEvent:   {integration(ScopeRunsPR)},
	RunnerMappingSet:       {role(domain.RoleEngineer)},
	DispatchSettingsRead:   {role(domain.RoleViewer)},
	DispatchSettingsUpdate: {role(domain.RoleLead)},
	UserNoticesList:        {human},
	UserNoticesAck:         {human},

	// The MCP endpoint serves session tokens only. Its resource is always
	// the caller's own session, and each tool then authorizes its own
	// actions (ADR-0007).
	MCPConnect: {ownSession("")},

	// The merge check reads state and writes nothing. A session token is
	// refused, so an agent cannot probe its own gate (ADR-0008).
	MergeCheckRun: {role(domain.RoleViewer), integration(ScopeChecksRead)},

	// A lead turns auto-merge eligibility on and sets the budgets. The check
	// writes only its audit row, so the merge check's callers may run it,
	// and a session token is refused for the same reason. Only CI reports
	// budget values, with its own scope (ADR-0022).
	AutomergeRead:   {role(domain.RoleViewer)},
	AutomergeUpdate: {role(domain.RoleLead)},
	AutomergeCheck:  {role(domain.RoleViewer), integration(ScopeChecksRead)},
	BudgetsReport:   {integration(ScopeBudgetsReport)},

	// /metrics asks for a token only when the coordinator listens beyond
	// loopback (ADR-0008). Its resource is the caller's own org.
	MetricsRead: {role(domain.RoleAdmin), integration(ScopeMetricsRead)},

	// Agents ask and propose. Only people answer and review (ADR-0009, T2).
	QuestionsCreate: {ownSession(ScopeQuestionsCreate)},
	QuestionsRead:   {role(domain.RoleViewer), ownSession(ScopeQuestionsCreate)},
	QuestionsList:   {role(domain.RoleViewer)},
	// A product question needs a requester or above, a technical one an
	// engineer or above. The question carries its floor.
	QuestionsAnswer:  {resourceFloor},
	DecisionsPropose: {ownSession(ScopeDecisionsPropose)},
	DecisionsList:    {role(domain.RoleViewer), sessionInProject("", Full)},
	DecisionsRead:    {role(domain.RoleViewer), sessionInProject("", Full)},
	// A lead or admin reviews, and never the person whose session proposed
	// the decision, so no one approves their own agent's proposal.
	DecisionsReview: {all(role(domain.RoleLead), notOwner)},
	PRDUpdate:       {ownSession(ScopePRDUpdate)},
	PRDRead:         {role(domain.RoleViewer), sessionInProject("", Full)},
	StatsRead:       {role(domain.RoleViewer)},

	// The knowledge base is the project's shared record, like its decisions
	// and PRDs, so every session of the project searches it. A document
	// steers every agent that finds it, so only an engineer or above adds
	// one, and its author or a lead removes it (ADR-0024).
	ContextSearch: {role(domain.RoleViewer), sessionInProject("", Full)},
	ContextList:   {role(domain.RoleViewer)},
	ContextRead:   {role(domain.RoleViewer)},
	ContextAdd:    {role(domain.RoleEngineer)},
	ContextRemove: {resourceOwner, role(domain.RoleLead)},

	// A person links and unlinks their own Slack user. An admin mints a code
	// for someone with no CLI and unlinks anyone. The bot redeems codes and
	// moves the outbox with its integration token (ADR-0010 section 10).
	SlackLinkCodeCreate:    {human},
	SlackLinkCodeCreateFor: {role(domain.RoleAdmin)},
	SlackLinkRead:          {human},
	SlackUnlink:            {human},
	SlackUnlinkFor:         {role(domain.RoleAdmin)},
	SlackLinkCreate:        {integration(ScopeSlackActAsVerifiedUser)},
	SlackDeliveriesLease:   {integration(ScopeSlackActAsVerifiedUser)},
	SlackDeliveriesAck:     {integration(ScopeSlackActAsVerifiedUser)},
	// The bot hands over a channel message, and the channel's triggers
	// decide what it registers (ADR-0021).
	SlackTriggerMessage: {integration(ScopeSlackActAsVerifiedUser)},

	// Only an admin installs or reads the license (ADR-0013 section 11).
	LicenseInstall: {role(domain.RoleAdmin)},
	LicenseRead:    {role(domain.RoleAdmin)},

	// Any signed-in person may connect their own computer, as anyone with an
	// invite may. Only a browser session does it: a stolen CLI token cannot
	// approve a second computer (ADR-0028).
	JoinRead:       {browser},
	JoinDecide:     {browser},
	BrowserSignOut: {browser},
}

// delegated lists the only actions a linked Slack user may take through the
// bot (ADR-0010 section 3.4, ADR-0019 for intents.dispatch, and ADR-0024 F3
// for context.add). Each still passes its own rule as that user, so only a
// linked engineer or above adds a knowledge-base document. Tokens, users,
// invites, integration tokens, project and threshold changes, sessions,
// claims, the merge check, MCP, and reading or removing documents stay out
// of reach of a compromised bot.
var delegated = map[Action]bool{
	MeRead:          true,
	ProjectsList:    true,
	ProjectsRead:    true,
	IntentsCheck:    true,
	IntentsCreate:   true,
	IntentsRead:     true,
	IntentsDispatch: true,
	ContextAdd:      true,
	QuestionsRead:   true,
	QuestionsAnswer: true,
	DecisionsRead:   true,
	DecisionsReview: true,
	SlackUnlink:     true,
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
	if p.Via != ViaDirect && !delegated[a] {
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

// apiCaller allows every kind of token but the two that serve one narrow
// purpose: a runner's and a browser session.
func apiCaller(p Principal, _ Resource) Grant {
	if p.Kind == domain.TokenRunner || p.Kind == domain.TokenBrowser {
		return Deny
	}
	return Full
}

// browser allows a person signed in to the pages.
func browser(p Principal, _ Resource) Grant {
	if p.Kind == domain.TokenBrowser && p.UserID != uuid.Nil {
		return Full
	}
	return Deny
}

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

// notOwner allows anyone but the resource's owner. It denies when the
// resource names no owner, so a caller that forgot to load one fails closed.
// Use it inside all().
func notOwner(p Principal, r Resource) Grant {
	if r.OwnerUserID == uuid.Nil || p.UserID == r.OwnerUserID {
		return Deny
	}
	return Full
}

// resourceFloor allows a human whose role is at least the resource's floor.
func resourceFloor(p Principal, r Resource) Grant {
	if r.Floor == "" || !r.Floor.Valid() {
		return Deny
	}
	return role(r.Floor)(p, r)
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

// ownRunner allows a runner token acting on its own runner.
func ownRunner(p Principal, r Resource) Grant {
	if p.Kind != domain.TokenRunner || r.RunnerID == uuid.Nil || p.RunnerID != r.RunnerID {
		return Deny
	}
	return Full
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
