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
}

func newFixture() fixture {
	return fixture{
		org: uuid.New(), otherOrg: uuid.New(), project: uuid.New(), otherProject: uuid.New(),
		session: uuid.New(), peerSession: uuid.New(), otherSession: uuid.New(), owner: uuid.New(),
	}
}

// principals are the columns of the expectation table, in order.
var principalNames = []string{
	"admin-token", "admin-user", "lead", "owner", "engineer", "requester", "viewer",
	"session-own", "session-peer", "session-other-project", "integration", "foreign-admin",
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
	}
}

// expected holds one row per action. Each column is a principal from
// principalNames: F is Full, S is Summary, and . is Deny. The resource is
// session "session-own" of project P, owned by "owner".
var expected = map[Action]string{
	MeRead:                  "FFFFFFFFFFF.",
	ServerRead:              "FFFFFFF.....",
	UsersCreate:             "FF..........",
	UsersList:               "FFF.........",
	InvitesCreate:           "FF..........",
	TokensList:              "FFFFFFF.....",
	TokensRevoke:            "FF.F........",
	IntegrationTokensCreate: "FF..........",
	ProjectsCreate:          "FFF.........",
	ProjectsList:            "FFFFFFF.....",
	ProjectsRead:            "FFFFFFFFF...",
	ProjectsUpdate:          "FFF.........",
	SessionsCreate:          "FFFFF.......",
	SessionsList:            "FFFFFFFSS...",
	SessionsRead:            "FFFFFFFFS...",
	SessionsTransition:      "FF.F...F....",
	SessionsHeartbeat:       "...F...F....",
	SessionRefresh:          ".......F....",
	ClaimsCreate:            ".......F....",
	ClaimsRelease:           "FF.F...F....",
	ClaimsList:              "FFFFFFFFS...",
	ProjectClaimsList:       "FFFFFFFSS...",
	NoticesList:             "FF.F...F....",
	NoticesAck:              "...F...F....",
	NotesPost:               ".......F....",
	PlansSubmit:             ".......F....",
	SnapshotsCreate:         ".......F....",
	SessionDiffRead:         "FFFFFFFFF...",
	IntentsCheck:            "FFFFFF......",
	IntentsCreate:           "FFFFFF......",
	IntentsList:             "FFFFFFFSS...",
	IntentsRead:             "FFSFSSSSS...",
	IntentsTransition:       "FFFF........",
	IntentsStart:            "FFFF........",
	IntentThresholdsRead:    "FFFFFFF.....",
	IntentThresholdsUpdate:  "FFF.........",
	UserNoticesList:         "FFFFFFF.....",
	UserNoticesAck:          "FFFFFFF.....",
	MCPConnect:              ".......F....",
	MergeCheckRun:           "FFFFFFF...F.",
	MetricsRead:             "FF..........",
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
	res := Resource{OrgID: f.org, ProjectID: f.project, SessionID: f.session, OwnerUserID: f.owner}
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
	peerReads := []Action{MeRead, ProjectsRead, SessionDiffRead}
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
