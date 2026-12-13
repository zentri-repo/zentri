// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/domain"
)

type fixture struct {
	org, otherOrg, project, otherProject uuid.UUID
	session, peerSession, otherSession   uuid.UUID
	owner                                uuid.UUID
	runner, otherRunner                  uuid.UUID
}

func newFixture() fixture {
	return fixture{
		org: uuid.New(), otherOrg: uuid.New(), project: uuid.New(), otherProject: uuid.New(),
		session: uuid.New(), peerSession: uuid.New(), otherSession: uuid.New(), owner: uuid.New(),
		runner: uuid.New(), otherRunner: uuid.New(),
	}
}

// principals are the columns of the expectation table, in order.
var principalNames = []string{
	"admin-token", "admin-user", "lead", "owner", "engineer", "requester", "viewer",
	"session-own", "session-peer", "session-other-project", "integration", "foreign-admin",
	"runner-own", "runner-other", "browser-admin", "browser-owner",
}

func (f fixture) principals() map[string]Principal {
	user := func(r domain.Role, id uuid.UUID) Principal {
		return Principal{Kind: domain.TokenUser, OrgID: f.org, UserID: id, Role: r, Scopes: []string{userScope(r)}}
	}
	session := func(sid, pid uuid.UUID) Principal {
		return Principal{Kind: domain.TokenSession, OrgID: f.org, UserID: f.owner, SessionID: sid, ProjectID: pid, Scopes: SessionScopes}
	}
	return map[string]Principal{
		"admin-token":           {Kind: domain.TokenAdmin, OrgID: f.org, UserID: uuid.New(), Role: domain.RoleAdmin, Scopes: []string{ScopeAll}},
		"admin-user":            user(domain.RoleAdmin, uuid.New()),
		"lead":                  user(domain.RoleLead, uuid.New()),
		"owner":                 user(domain.RoleEngineer, f.owner),
		"engineer":              user(domain.RoleEngineer, uuid.New()),
		"requester":             user(domain.RoleRequester, uuid.New()),
		"viewer":                user(domain.RoleViewer, uuid.New()),
		"session-own":           session(f.session, f.project),
		"session-peer":          session(f.peerSession, f.project),
		"session-other-project": session(f.otherSession, f.otherProject),
		"integration":           {Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeChecksRead}},
		"foreign-admin":         {Kind: domain.TokenAdmin, OrgID: f.otherOrg, UserID: uuid.New(), Role: domain.RoleAdmin, Scopes: []string{ScopeAll}},
		"runner-own":            {Kind: domain.TokenRunner, OrgID: f.org, RunnerID: f.runner, Scopes: []string{}},
		"runner-other":          {Kind: domain.TokenRunner, OrgID: f.org, RunnerID: f.otherRunner, Scopes: []string{}},
		"browser-admin":         {Kind: domain.TokenBrowser, OrgID: f.org, UserID: uuid.New(), Role: domain.RoleAdmin, Scopes: []string{userScope(domain.RoleAdmin)}},
		"browser-owner":         {Kind: domain.TokenBrowser, OrgID: f.org, UserID: f.owner, Role: domain.RoleEngineer, Scopes: []string{userScope(domain.RoleEngineer)}},
	}
}

// expected holds one row per action. Each column is a principal from
// principalNames: F is Full, S is Summary, and . is Deny. The resource is
// session "session-own" of project P, owned by "owner", with floor engineer.
var expected = map[Action]string{
	MeRead:                  "FFFFFFFFFFF.....",
	ServerRead:              "FFFFFFF.........",
	UsersCreate:             "FF..............",
	UsersList:               "FFF.............",
	InvitesCreate:           "FF..............",
	UsersSkillSet:           "FF.F............",
	TokensList:              "FFFFFFF.........",
	TokensRevoke:            "FF.F............",
	IntegrationTokensCreate: "FF..............",
	ProjectsCreate:          "FFF.............",
	ProjectsList:            "FFFFFFF.........",
	ProjectsRead:            "FFFFFFFFF.......",
	ProjectsUpdate:          "FFF.............",
	SessionsCreate:          "FFFFF...........",
	SessionsList:            "FFFFFFFSS.......",
	SessionsRead:            "FFFFFFFFS.......",
	SessionsTransition:      "FF.F...F........",
	SessionsHeartbeat:       "...F...F........",
	SessionRefresh:          ".......F........",
	ClaimsCreate:            ".......F........",
	ClaimsRelease:           "FF.F...F........",
	ClaimsList:              "FFFFFFFFS.......",
	ProjectClaimsList:       "FFFFFFFSS.......",
	NoticesList:             "FF.F...F........",
	NoticesAck:              "...F...F........",
	NotesPost:               ".......F........",
	PlansSubmit:             ".......F........",
	SnapshotsCreate:         ".......F........",
	SessionDiffRead:         "FFFFFFFFF.......",
	SessionReportRead:       "FFFFFFFF........",
	SessionRetroRead:        "FFFF............",
	SessionContextRead:      "FFFFFFFF........",
	IntentsCheck:            "FFFFFF..........",
	IntentsCreate:           "FFFFFF..........",
	IntentsList:             "FFFFFFFSS.......",
	IntentsRead:             "FFSFSSSSS.......",
	IntentsTransition:       "FFFF............",
	IntentsStart:            "FFFF............",
	IntentThresholdsRead:    "FFFFFFF.........",
	IntentThresholdsUpdate:  "FFF.............",
	RouterRead:              "FFFFFFF.........",
	RouterUpdate:            "FFF.............",
	TriggersCreate:          "FFF.............",
	TriggersList:            "FFFFFFF.........",
	TriggersRead:            "FFFFFFF.........",
	TriggersUpdate:          "FFF.............",
	TriggersDelete:          "FFF.............",
	UserNoticesList:         "FFFFFFF.........",
	UserNoticesAck:          "FFFFFFF.........",
	MCPConnect:              ".......F........",
	MergeCheckRun:           "FFFFFFF...F.....",
	AutomergeRead:           "FFFFFFF.........",
	AutomergeUpdate:         "FFF.............",
	AutomergeCheck:          "FFFFFFF...F.....",
	BudgetsReport:           "................",
	MetricsRead:             "FF..............",
	QuestionsCreate:         ".......F........",
	QuestionsRead:           "FFFFFFFF........",
	QuestionsList:           "FFFFFFF.........",
	QuestionsAnswer:         "FFFFF...........",
	DecisionsPropose:        ".......F........",
	DecisionsList:           "FFFFFFFFF.......",
	DecisionsRead:           "FFFFFFFFF.......",
	DecisionsReview:         "FFF.............",
	PRDUpdate:               ".......F........",
	PRDRead:                 "FFFFFFFFF.......",
	ContextSearch:           "FFFFFFFFF.......",
	ContextList:             "FFFFFFF.........",
	ContextRead:             "FFFFFFF.........",
	ContextAdd:              "FFFFF...........",
	ContextRemove:           "FFFF............",
	StatsRead:               "FFFFFFF.........",

	SlackLinkCodeCreate:    "FFFFFFF.........",
	SlackLinkCodeCreateFor: "FF..............",
	SlackLinkRead:          "FFFFFFF.........",
	SlackUnlink:            "FFFFFFF.........",
	SlackUnlinkFor:         "FF..............",
	SlackLinkCreate:        "................",
	SlackDeliveriesLease:   "................",
	SlackDeliveriesAck:     "................",
	SlackTriggerMessage:    "................",
	LicenseInstall:         "FF..............",
	LicenseRead:            "FF..............",
	JoinRead:               "..............FF",
	JoinDecide:             "..............FF",
	BrowserSignOut:         "..............FF",

	RunnersCreate:          "FF..............",
	RunnersList:            "FFFFFFF.........",
	RunnersDelete:          "FF..............",
	RunnerLease:            "............F...",
	RunnerHeartbeat:        "............F...",
	RunnerReport:           "............F...",
	RunPullRequestsLease:   "................",
	RunPullRequestsAck:     "................",
	RunPullRequestsEvent:   "................",
	RunnerProvidersReport:  "............F...",
	RunnerMappingSet:       "FFFFF...........",
	IntentsDispatch:        "FFFF............",
	DispatchSettingsRead:   "FFFFFFF.........",
	DispatchSettingsUpdate: "FFF.............",
}

func grantLetter(g Grant) byte {
	switch g {
	case Full:
		return 'F'
	case Summary:
		return 'S'
	default:
		return '.'
	}
}

func TestAuthorizeTable(t *testing.T) {
	f := newFixture()
	ps := f.principals()
	res := Resource{OrgID: f.org, ProjectID: f.project, SessionID: f.session, OwnerUserID: f.owner, Floor: domain.RoleEngineer, RunnerID: f.runner}
	for action, want := range expected {
		if len(want) != len(principalNames) {
			t.Fatalf("%s: expectation has %d columns, want %d", action, len(want), len(principalNames))
		}
		var got strings.Builder
		for _, name := range principalNames {
			got.WriteByte(grantLetter(Authorize(ps[name], action, res)))
		}
		if got.String() != want {
			var diff []string
			for i, name := range principalNames {
				if got.String()[i] != want[i] {
					diff = append(diff, fmt.Sprintf("%s got %c want %c", name, got.String()[i], want[i]))
				}
			}
			t.Errorf("%s: %s", action, strings.Join(diff, ", "))
		}
	}
}

// Every action in the rules table has a row of expectations, and the reverse.
func TestAuthorizeTableCoversEveryAction(t *testing.T) {
	for _, a := range Actions() {
		if _, ok := expected[a]; !ok {
			t.Errorf("action %s has no expectations", a)
		}
	}
	for a := range expected {
		if !slices.Contains(Actions(), a) {
			t.Errorf("expectations name unknown action %s", a)
		}
	}
}

// An integration token reads metrics only with scope metrics:read, and a
// user token that somehow carries the scope does not pass as one.
func TestMetricsReadNeedsTheIntegrationScope(t *testing.T) {
	f := newFixture()
	res := Resource{OrgID: f.org}
	scraper := Principal{Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeMetricsRead}}
	if g := Authorize(scraper, MetricsRead, res); g != Full {
		t.Fatalf("metrics:read integration got %v", g)
	}
	scraper.OrgID = f.otherOrg
	if g := Authorize(scraper, MetricsRead, res); g != Deny {
		t.Fatalf("integration of another org got %v", g)
	}
	user := Principal{Kind: domain.TokenUser, OrgID: f.org, Role: domain.RoleLead, Scopes: []string{ScopeMetricsRead}}
	if g := Authorize(user, MetricsRead, res); g != Deny {
		t.Fatalf("lead with a stray metrics:read scope got %v", g)
	}
}

// The merge check takes an integration token only with scope checks:read. A
// metrics scraper, another org's checker, and a session token that somehow
// carries the scope are all refused.
func TestMergeCheckNeedsTheChecksScope(t *testing.T) {
	f := newFixture()
	res := Resource{OrgID: f.org, ProjectID: f.project}
	checker := Principal{Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeChecksRead}}
	if g := Authorize(checker, MergeCheckRun, res); g != Full {
		t.Fatalf("checks:read integration got %v", g)
	}
	scraper := Principal{Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeMetricsRead}}
	if g := Authorize(scraper, MergeCheckRun, res); g != Deny {
		t.Fatalf("metrics:read integration got %v", g)
	}
	checker.OrgID = f.otherOrg
	if g := Authorize(checker, MergeCheckRun, res); g != Deny {
		t.Fatalf("integration of another org got %v", g)
	}
	session := Principal{Kind: domain.TokenSession, OrgID: f.org, SessionID: f.session, ProjectID: f.project, Scopes: append([]string{ScopeChecksRead}, SessionScopes...)}
	if g := Authorize(session, MergeCheckRun, res); g != Deny {
		t.Fatalf("session token with checks:read got %v", g)
	}
}

func TestUnknownActionIsDenied(t *testing.T) {
	f := newFixture()
	if g := Authorize(f.principals()["admin-token"], Action("nope"), Resource{OrgID: f.org}); g != Deny {
		t.Fatalf("unknown action granted %v", g)
	}
}

func TestSessionScopeIsRequired(t *testing.T) {
	f := newFixture()
	p := f.principals()["session-own"]
	p.Scopes = []string{ScopeSessionsRead}
	res := Resource{OrgID: f.org, ProjectID: f.project, SessionID: f.session, OwnerUserID: f.owner}
	if g := Authorize(p, ClaimsCreate, res); g != Deny {
		t.Fatalf("claims.create without claims:own granted %v", g)
	}
}

// Threat T1 at the decision layer: a session token never gets Full on
// another session's resources, except the reads that exist for peers. A
// session reads a peer's diff in full (ADR-0007, section 10).
func TestSessionTokenCannotTouchOtherSession(t *testing.T) {
	f := newFixture()
	ps := f.principals()
	other := Resource{OrgID: f.org, ProjectID: f.project, SessionID: f.peerSession, OwnerUserID: uuid.New()}
	// Decisions and PRDs are the project's shared record, so every session
	// of the project reads them whole (ADR-0009 §8).
	peerReads := []Action{MeRead, ProjectsRead, SessionDiffRead, DecisionsList, DecisionsRead, PRDRead, ContextSearch}
	for _, name := range []string{"session-own", "session-other-project"} {
		for _, a := range Actions() {
			if g := Authorize(ps[name], a, other); g == Full && !slices.Contains(peerReads, a) {
				t.Errorf("%s got Full for %s on another session", name, a)
			}
		}
	}
}

// A requester's intent is queued, and the requester may not start it: that
// would create a session, which needs engineer.
func TestRequesterCannotStartOwnIntent(t *testing.T) {
	f := newFixture()
	p := f.principals()["owner"]
	p.Role = domain.RoleRequester
	res := Resource{OrgID: f.org, ProjectID: f.project, OwnerUserID: f.owner}
	if g := Authorize(p, IntentsStart, res); g != Deny {
		t.Fatalf("requester started its own intent: %v", g)
	}
}

func TestDemotedUserLosesRights(t *testing.T) {
	f := newFixture()
	p := f.principals()["lead"]
	p.Role = domain.RoleViewer // Authenticate reads the current role.
	if g := Authorize(p, ProjectsCreate, Resource{OrgID: f.org}); g != Deny {
		t.Fatalf("viewer created a project: %v", g)
	}
}

// T2: a session token cannot answer or approve anything, even when its
// owner could, and even carrying every scope.
func TestSessionTokenCannotApprove(t *testing.T) {
	f := newFixture()
	lead := uuid.New()
	tok := Principal{Kind: domain.TokenSession, OrgID: f.org, UserID: lead, Role: domain.RoleLead,
		SessionID: f.session, ProjectID: f.project, Scopes: []string{ScopeAll}}
	other := uuid.New()
	for _, c := range []struct {
		a Action
		r Resource
	}{
		{DecisionsReview, Resource{OrgID: f.org, ProjectID: f.project, SessionID: f.session, OwnerUserID: other}},
		{QuestionsAnswer, Resource{OrgID: f.org, ProjectID: f.project, SessionID: f.session, Floor: domain.RoleViewer}},
	} {
		if g := Authorize(tok, c.a, c.r); g != Deny {
			t.Errorf("session token got %v on %s, want Deny", g, c.a)
		}
	}
}

// A skill level is set by its user or an admin, never by a lead for someone
// else, and never by a token that is not a person's, even one whose session
// belongs to the user and carries every scope.
func TestSkillLevelIsSetBySelfOrAdmin(t *testing.T) {
	f := newFixture()
	target := uuid.New()
	res := Resource{OrgID: f.org, OwnerUserID: target}
	user := func(r domain.Role, id uuid.UUID) Principal {
		return Principal{Kind: domain.TokenUser, OrgID: f.org, UserID: id, Role: r, Scopes: []string{userScope(r)}}
	}
	for _, c := range []struct {
		name string
		p    Principal
		want Grant
	}{
		{"admin", user(domain.RoleAdmin, uuid.New()), Full},
		{"self", user(domain.RoleViewer, target), Full},
		{"another user", user(domain.RoleEngineer, uuid.New()), Deny},
		{"lead on someone else", user(domain.RoleLead, uuid.New()), Deny},
		{"session token of the user", Principal{Kind: domain.TokenSession, OrgID: f.org, UserID: target, Role: domain.RoleAdmin,
			SessionID: f.session, ProjectID: f.project, Scopes: []string{ScopeAll}}, Deny},
		{"integration token", Principal{Kind: domain.TokenIntegration, OrgID: f.org, UserID: target, Role: domain.RoleAdmin,
			Scopes: []string{ScopeAll}}, Deny},
	} {
		if g := Authorize(c.p, UsersSkillSet, res); g != c.want {
			t.Errorf("%s got %v, want %v", c.name, g, c.want)
		}
	}
}

// T2: whoever owns the session that proposed a decision cannot review it,
// whatever their role, and a review with no proposer loaded is refused.
func TestOwnerCannotSelfApproveHighRisk(t *testing.T) {
	f := newFixture()
	for _, r := range []domain.Role{domain.RoleLead, domain.RoleAdmin} {
		owner := Principal{Kind: domain.TokenUser, OrgID: f.org, UserID: f.owner, Role: r, Scopes: []string{userScope(r)}}
		res := Resource{OrgID: f.org, ProjectID: f.project, OwnerUserID: f.owner}
		if g := Authorize(owner, DecisionsReview, res); g != Deny {
			t.Errorf("%s owner got %v reviewing their own decision, want Deny", r, g)
		}
		admin := Principal{Kind: domain.TokenAdmin, OrgID: f.org, UserID: f.owner, Role: domain.RoleAdmin, Scopes: []string{ScopeAll}}
		if g := Authorize(admin, DecisionsReview, res); g != Deny {
			t.Errorf("owner's admin token got %v, want Deny", g)
		}
		peer := Principal{Kind: domain.TokenUser, OrgID: f.org, UserID: uuid.New(), Role: r, Scopes: []string{userScope(r)}}
		if g := Authorize(peer, DecisionsReview, res); g != Full {
			t.Errorf("another %s got %v, want Full", r, g)
		}
		if g := Authorize(peer, DecisionsReview, Resource{OrgID: f.org, ProjectID: f.project}); g != Deny {
			t.Errorf("review with no proposer got %v, want Deny", g)
		}
	}
}

// A question's floor decides who answers it. A missing floor answers no one.
func TestAnswerFloor(t *testing.T) {
	f := newFixture()
	requester := Principal{Kind: domain.TokenUser, OrgID: f.org, UserID: uuid.New(), Role: domain.RoleRequester}
	product := Resource{OrgID: f.org, ProjectID: f.project, Floor: domain.QuestionProduct.Floor()}
	technical := Resource{OrgID: f.org, ProjectID: f.project, Floor: domain.QuestionTechnical.Floor()}
	if g := Authorize(requester, QuestionsAnswer, product); g != Full {
		t.Errorf("requester on a product question got %v, want Full", g)
	}
	if g := Authorize(requester, QuestionsAnswer, technical); g != Deny {
		t.Errorf("requester on a technical question got %v, want Deny", g)
	}
	if g := Authorize(requester, QuestionsAnswer, Resource{OrgID: f.org, Floor: "root"}); g != Deny {
		t.Errorf("unknown floor got %v, want Deny", g)
	}
}

// The bot's own actions need the Slack scope on an integration token.
func TestSlackBotActionsNeedTheSlackScope(t *testing.T) {
	f := newFixture()
	res := Resource{OrgID: f.org}
	bot := Principal{Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeSlackActAsVerifiedUser}}
	checker := Principal{Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeChecksRead}}
	admin := f.principals()["admin-token"]
	for _, a := range []Action{SlackLinkCreate, SlackDeliveriesLease, SlackDeliveriesAck} {
		if g := Authorize(bot, a, res); g != Full {
			t.Errorf("%s: the Slack bot got %v", a, g)
		}
		if g := Authorize(checker, a, res); g != Deny {
			t.Errorf("%s: a checks:read integration got %v", a, g)
		}
		if g := Authorize(admin, a, res); g != Deny {
			t.Errorf("%s: an admin token got %v", a, g)
		}
	}
}

// The GitHub App's pull request actions need runs:pr on an integration
// token, and nothing else grants them.
func TestRunPullRequestActionsNeedTheRunsPRScope(t *testing.T) {
	f := newFixture()
	res := Resource{OrgID: f.org}
	app := Principal{Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeRunsPR}}
	checker := Principal{Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeChecksRead}}
	admin := f.principals()["admin-token"]
	for _, a := range []Action{RunPullRequestsLease, RunPullRequestsAck, RunPullRequestsEvent} {
		if g := Authorize(app, a, res); g != Full {
			t.Errorf("%s: the GitHub App got %v", a, g)
		}
		if g := Authorize(checker, a, res); g != Deny {
			t.Errorf("%s: a checks:read integration got %v", a, g)
		}
		if g := Authorize(admin, a, res); g != Deny {
			t.Errorf("%s: an admin token got %v", a, g)
		}
	}
}

// A delegated principal takes an action only when the allowlist names it,
// and then only when the linked user's own rule allows it.
func TestDelegatedPrincipalsTakeOnlyAllowlistedActions(t *testing.T) {
	f := newFixture()
	res := Resource{OrgID: f.org, ProjectID: f.project, SessionID: f.session, OwnerUserID: f.owner, Floor: domain.RoleEngineer}
	bot := Principal{TokenID: uuid.New(), Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeSlackActAsVerifiedUser}}
	reachable := map[Action]bool{}
	for _, a := range Actions() {
		for _, r := range domain.Roles {
			for _, id := range []uuid.UUID{uuid.New(), f.owner} {
				d := Delegate(bot, id, "someone", r)
				direct := d
				direct.Via = ViaDirect
				got, want := Authorize(d, a, res), Authorize(direct, a, res)
				if !delegated[a] {
					want = Deny
				}
				if got != want {
					t.Errorf("%s: delegated %s (owner %v) got %v, want %v", a, r, id == f.owner, got, want)
				}
				if got != Deny {
					reachable[a] = true
				}
			}
		}
	}
	for a := range delegated {
		if !slices.Contains(Actions(), a) {
			t.Errorf("the allowlist names unknown action %s", a)
		}
		if !reachable[a] {
			t.Errorf("no delegated role can take allowlisted action %s", a)
		}
	}
	if g := Authorize(Delegate(bot, uuid.New(), "admin", domain.RoleAdmin), IntentsStart, res); g != Deny {
		t.Errorf("a delegated admin started an intent: %v", g)
	}
}

// Through Slack, decisions.review keeps its rule: a lead who did not
// propose the decision.
func TestDelegatedReviewFollowsTheReviewRule(t *testing.T) {
	f := newFixture()
	res := Resource{OrgID: f.org, ProjectID: f.project, OwnerUserID: f.owner}
	bot := Principal{TokenID: uuid.New(), Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeSlackActAsVerifiedUser}}
	for _, c := range []struct {
		name string
		p    Principal
		want Grant
	}{
		{"engineer", Delegate(bot, uuid.New(), "eng", domain.RoleEngineer), Deny},
		{"lead", Delegate(bot, uuid.New(), "lead", domain.RoleLead), Full},
		{"proposer", Delegate(bot, f.owner, "owner", domain.RoleLead), Deny},
	} {
		if g := Authorize(c.p, DecisionsReview, res); g != c.want {
			t.Errorf("delegated %s got %v, want %v", c.name, g, c.want)
		}
	}
}

// Through Slack, intents.dispatch keeps its rule: a lead dispatches any
// queued intent, an engineer only their own, and a requester none.
func TestDelegatedDispatchFollowsTheDispatchRule(t *testing.T) {
	f := newFixture()
	res := Resource{OrgID: f.org, ProjectID: f.project, OwnerUserID: f.owner}
	bot := Principal{TokenID: uuid.New(), Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeSlackActAsVerifiedUser}}
	for _, c := range []struct {
		name string
		p    Principal
		want Grant
	}{
		{"lead", Delegate(bot, uuid.New(), "lead", domain.RoleLead), Full},
		{"engineer", Delegate(bot, uuid.New(), "eng", domain.RoleEngineer), Deny},
		{"owning engineer", Delegate(bot, f.owner, "owner", domain.RoleEngineer), Full},
		{"owning requester", Delegate(bot, f.owner, "owner", domain.RoleRequester), Deny},
	} {
		if g := Authorize(c.p, IntentsDispatch, res); g != c.want {
			t.Errorf("delegated %s got %v, want %v", c.name, g, c.want)
		}
	}
}

func TestDelegatedContextAddFollowsTheAddRule(t *testing.T) {
	f := newFixture()
	res := Resource{OrgID: f.org, ProjectID: f.project, OwnerUserID: f.owner}
	bot := Principal{TokenID: uuid.New(), Kind: domain.TokenIntegration, OrgID: f.org, Scopes: []string{ScopeSlackActAsVerifiedUser}}
	for _, c := range []struct {
		name string
		p    Principal
		want Grant
	}{
		{"lead", Delegate(bot, uuid.New(), "lead", domain.RoleLead), Full},
		{"engineer", Delegate(bot, uuid.New(), "eng", domain.RoleEngineer), Full},
		{"requester", Delegate(bot, uuid.New(), "req", domain.RoleRequester), Deny},
		{"viewer", Delegate(bot, uuid.New(), "view", domain.RoleViewer), Deny},
	} {
		if g := Authorize(c.p, ContextAdd, res); g != c.want {
			t.Errorf("delegated %s add got %v, want %v", c.name, g, c.want)
		}
	}
	// Removing stays out of reach, even for the document's author or a lead.
	for _, p := range []Principal{
		Delegate(bot, f.owner, "owner", domain.RoleEngineer),
		Delegate(bot, uuid.New(), "lead", domain.RoleLead),
	} {
		if g := Authorize(p, ContextRemove, res); g != Deny {
			t.Errorf("delegated %s remove got %v, want Deny", p.Handle, g)
		}
	}
}
