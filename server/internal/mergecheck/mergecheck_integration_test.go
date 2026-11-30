// SPDX-License-Identifier: Apache-2.0

//go:build integration

package mergecheck_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/mergecheck"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/testdb"
)

const prompt = "Fix the login timeout in auth/login.go"

func branch(id uuid.UUID) string { return "zentri/fix-login-" + id.String()[28:] }

func request(ref string, files ...string) mergecheck.Request {
	if files == nil {
		files = []string{}
	}
	return mergecheck.Request{HeadRef: ref, HeadSHA: strings.Repeat("c", 40), BaseRef: "main", PullRequest: 1, Files: files}
}

func run(t *testing.T, w *testdb.World, p projects.Project, in mergecheck.Request) mergecheck.Verdict {
	t.Helper()
	v, err := w.MergeCheck.Run(testdb.Ctx(t), p, in)
	if err != nil {
		t.Fatalf("merge check %s: %v", in.HeadRef, err)
	}
	return v
}

func rules(v mergecheck.Verdict) string {
	var out []string
	for _, f := range v.Findings {
		p := "-"
		if f.Path != nil {
			p = *f.Path
		}
		out = append(out, string(f.Rule)+":"+p)
	}
	return strings.Join(out, " ")
}

func claim(t *testing.T, w *testdb.World, who testdb.Caller, session uuid.UUID, paths ...string) claims.Result {
	t.Helper()
	r, err := w.Claims.Request(testdb.Ctx(t), who.P.Actor(), session, paths, claims.Options{})
	if err != nil {
		t.Fatalf("claim %v: %v", paths, err)
	}
	return r
}

func startIntent(t *testing.T, w *testdb.World, who testdb.Caller, p projects.Project, text string, res domain.Resolution) intents.RegisterResult {
	t.Helper()
	r, err := w.Intents.Register(testdb.Ctx(t), who.P, p, intents.RegisterInput{Input: intents.Input{Prompt: text}, Resolution: res})
	if err != nil || !r.Registered || r.Session == nil {
		t.Fatalf("register %q: %v %+v", text, err, r)
	}
	return r
}

// end runs the session and then marks it done, which releases its claims
// and settles its intent.
func end(t *testing.T, w *testdb.World, who testdb.Caller, session uuid.UUID) {
	t.Helper()
	for _, to := range []domain.SessionStatus{domain.SessionRunning, domain.SessionDone} {
		if _, err := w.Sessions.Transition(testdb.Ctx(t), who.P.Actor(), session, to); err != nil {
			t.Fatalf("session to %s: %v", to, err)
		}
	}
}

// The claim half of ADR-0008's collision scenario, against Postgres: ana
// holds a file, ben edits it without a claim, a human branch touches it,
// and ana's release lets ben's claim and branch through.
func TestMergeCheckFollowsClaims(t *testing.T) {
	w := testdb.NewWorld(t)
	ana := w.User(t, "ana", domain.RoleEngineer)
	ben := w.User(t, "ben", domain.RoleEngineer)
	p := w.Project(t, "core")
	a := startIntent(t, w, ana, p, prompt, domain.ResolutionNone)
	b, _ := w.Session(t, ben, p.ID)

	claim(t, w, ana, a.Session.ID, "auth/login.go")
	if r := claim(t, w, ben, b.ID, "auth/login.go", "docs/login.md"); len(r.Denied) != 1 || len(r.Granted) != 1 {
		t.Fatalf("ben's claims: %+v", r)
	}

	if v := run(t, w, p, request(branch(a.Session.ID), "auth/login.go")); v.Conclusion != mergecheck.Success || *v.SessionID != a.Session.ID {
		t.Fatalf("ana's branch: %s %s", v.Conclusion, rules(v))
	}
	v := run(t, w, p, request(branch(b.ID), "auth/login.go", "docs/login.md"))
	if v.Conclusion != mergecheck.Failure || rules(v) != "unclaimed:auth/login.go held:auth/login.go" {
		t.Fatalf("ben's branch: %s %s", v.Conclusion, rules(v))
	}
	held := v.Findings[1]
	if *held.SessionID != a.Session.ID || held.IntentID == nil || *held.IntentID != a.Intent.ID {
		t.Fatalf("held names %+v, want ana's session and intent", held)
	}
	if !strings.Contains(v.Summary, "of ana holds it") {
		t.Fatalf("summary %q", v.Summary)
	}
	v = run(t, w, p, request("feature/login", "auth/login.go", "docs/other.md"))
	if rules(v) != "held:auth/login.go" || !strings.Contains(v.Summary, "not a Zentri session branch") {
		t.Fatalf("human branch: %s %q", rules(v), v.Summary)
	}

	end(t, w, ana, a.Session.ID)
	claim(t, w, ben, b.ID, "auth/login.go")
	if v := run(t, w, p, request(branch(b.ID), "auth/login.go", "docs/login.md")); v.Conclusion != mergecheck.Success {
		t.Fatalf("ben's branch after ana ended: %s", rules(v))
	}
	// ana's ended session still names her branch, and her released claim
	// still covers the file. ben holds it now.
	if v := run(t, w, p, request(branch(a.Session.ID), "auth/login.go")); rules(v) != "held:auth/login.go" {
		t.Fatalf("ana's branch after ben claimed: %s", rules(v))
	}
}

// Expired claims are history too: they cover the session's own files and
// hold nobody else's.
func TestExpiredClaimsCoverButDoNotHold(t *testing.T) {
	w := testdb.NewWorld(t)
	ana := w.User(t, "ana", domain.RoleEngineer)
	p := w.Project(t, "core")
	a, _ := w.Session(t, ana, p.ID)
	claim(t, w, ana, a.ID, "a.go")
	w.Clock.Advance(w.Claims.TTL() + time.Minute)
	if v := run(t, w, p, request(branch(a.ID), "a.go")); v.Conclusion != mergecheck.Success {
		t.Fatalf("own expired claim: %s", rules(v))
	}
	if v := run(t, w, p, request("main", "a.go")); v.Conclusion != mergecheck.Success {
		t.Fatalf("expired claim held: %s", rules(v))
	}
}

// The duplicate rule reads the registration as stored: a same-user run
// anyway outside the dedup window fails until the matched intent ends.
func TestDuplicateRuleFollowsTheMatchedIntent(t *testing.T) {
	w := testdb.NewWorld(t)
	ana := w.User(t, "ana", domain.RoleEngineer)
	p := w.Project(t, "core")
	first := startIntent(t, w, ana, p, prompt, domain.ResolutionNone)
	w.Clock.Advance(time.Minute)
	second := startIntent(t, w, ana, p, prompt, domain.ResolutionRunAnyway)
	if second.Intent.Class != domain.ClassActiveDuplicate {
		t.Fatalf("second intent is %s", second.Intent.Class)
	}

	v := run(t, w, p, request(branch(second.Session.ID)))
	if rules(v) != "duplicate:-" {
		t.Fatalf("got %s", rules(v))
	}
	d := v.Findings[0]
	if *d.IntentID != first.Intent.ID || d.SessionID == nil || *d.SessionID != first.Session.ID {
		t.Fatalf("duplicate names %+v, want intent %s in session %s", d, first.Intent.ID, first.Session.ID)
	}
	if v := run(t, w, p, request(branch(first.Session.ID))); v.Conclusion != mergecheck.Success {
		t.Fatalf("the first intent's branch: %s", rules(v))
	}

	end(t, w, ana, first.Session.ID)
	if v := run(t, w, p, request(branch(second.Session.ID))); v.Conclusion != mergecheck.Success {
		t.Fatalf("after the matched intent ended: %s", rules(v))
	}
}

// A branch names a session of the check's project only, and a suffix two
// sessions share names neither.
// ADR-0009, section 4, against Postgres: a high-risk decision blocks its
// session's branch until a lead approves it. A rejected one blocks until an
// accepted decision of the same session supersedes it, and that successor
// still counts after it is superseded in turn.
func TestDecisionRuleFollowsReviews(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	p := w.Project(t, "web")
	ben, lea := w.User(t, "ben", domain.RoleEngineer), w.User(t, "lea", domain.RoleLead)
	s, agent := w.Session(t, ben, p.ID)
	s2, agent2 := w.Session(t, ben, p.ID)
	propose := func(who testdb.Caller, session uuid.UUID, title string, supersedes *uuid.UUID) uuid.UUID {
		t.Helper()
		d, err := w.Decisions.Propose(ctx, who.P, session, decisions.Input{Title: title, Context: "Why " + title,
			Decision: title + ".", Consequences: "Some.", Risk: domain.RiskHigh, Supersedes: supersedes})
		if err != nil || d.Status != domain.DecisionProposed {
			t.Fatalf("propose %q: %v %+v", title, err, d)
		}
		return d.ID
	}
	review := func(id uuid.UUID, verdict domain.Verdict) {
		t.Helper()
		if _, err := w.Decisions.Review(ctx, lea.P, id, decisions.ReviewInput{Verdict: verdict}); err != nil {
			t.Fatalf("review: %v", err)
		}
	}
	check := func(want string, blocking ...uuid.UUID) {
		t.Helper()
		v := run(t, w, p, request(branch(s.ID)))
		if got := rules(v); got != want {
			t.Fatalf("got %q, want %q: %s", got, want, v.Summary)
		}
		for i, id := range blocking {
			if got := v.Findings[i].DecisionID; got == nil || *got != id || *v.Findings[i].SessionID != s.ID {
				t.Fatalf("finding %d = %+v, want decision %s", i, v.Findings[i], id)
			}
		}
	}

	check("")
	queue := propose(agent, s.ID, "Use a new job queue", nil)
	check("decision:-", queue)
	review(queue, domain.VerdictApproved)
	check("")

	drop := propose(agent, s.ID, "Drop the audit table", nil)
	review(drop, domain.VerdictRejected)
	check("decision:-", drop)
	// Another session's accepted successor does not clear this session's
	// rejection.
	review(propose(agent2, s2.ID, "Archive the audit table", &drop), domain.VerdictApproved)
	check("decision:-", drop)

	archive := propose(agent, s.ID, "Archive audit rows", &drop)
	check("decision:- decision:-", drop, archive)
	review(archive, domain.VerdictApproved)
	check("")
	review(propose(agent, s.ID, "Archive audit rows monthly", &archive), domain.VerdictApproved)
	check("")

	// The other session's branch is checked against its own decisions, and
	// its successor was accepted.
	if got := rules(run(t, w, p, request(branch(s2.ID)))); got != "" {
		t.Fatalf("second session's branch = %q", got)
	}
}

func TestSessionMatchIsPerProjectAndUnique(t *testing.T) {
	w := testdb.NewWorld(t)
	ana := w.User(t, "ana", domain.RoleEngineer)
	p := w.Project(t, "core")
	other := w.Project(t, "other")
	elsewhere, _ := w.Session(t, ana, other.ID)
	if v := run(t, w, p, request(branch(elsewhere.ID))); rules(v) != "session:-" || v.SessionID != nil {
		t.Fatalf("another project's session: %s", rules(v))
	}

	a, _ := w.Session(t, ana, p.ID)
	twin := uuid.MustParse(strings.Repeat("0", 8) + "-0000-7000-8000-0000" + a.ID.String()[28:])
	now := w.Clock.Now()
	if _, err := w.Owner.Exec(testdb.Ctx(t), `
		INSERT INTO sessions (id, project_id, user_id, status, created_at, last_heartbeat_at)
		VALUES ($1, $2, $3, 'running', $4, $4)`, twin, p.ID, ana.P.UserID, now); err != nil {
		t.Fatal(err)
	}
	v := run(t, w, p, request(branch(a.ID)))
	if rules(v) != "session:-" || !strings.Contains(v.Summary, "more than one session") {
		t.Fatalf("shared suffix: %s %q", rules(v), v.Summary)
	}
}

// A case-insensitive project compares the changed paths as its claims do.
func TestCaseInsensitiveProjectFoldsPaths(t *testing.T) {
	w := testdb.NewWorld(t)
	ana := w.User(t, "ana", domain.RoleEngineer)
	p, err := w.Projects.Create(testdb.Ctx(t), w.Admin.P.Actor(), w.Admin.P.OrgID, "mac", projects.Settings{CaseInsensitivePaths: true})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := w.Session(t, ana, p.ID)
	claim(t, w, ana, a.ID, "Auth/Login.go")
	if v := run(t, w, p, request(branch(a.ID), "auth/login.go", "AUTH/LOGIN.GO")); v.Conclusion != mergecheck.Success {
		t.Fatalf("got %s", rules(v))
	}
	if v := run(t, w, p, request("main", "auth/LOGIN.go")); rules(v) != "held:auth/LOGIN.go" {
		t.Fatalf("got %s", rules(v))
	}
}

func count(t *testing.T, w *testdb.World, table string) int {
	t.Helper()
	var n int
	if err := w.Owner.QueryRow(testdb.Ctx(t), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The route: who may call it, what it refuses, and the exact shape it
// answers with. It writes nothing, not even an audit row.
func TestMergeCheckOverHTTP(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	ana := w.User(t, "ana", domain.RoleEngineer)
	viewer := w.User(t, "vic", domain.RoleViewer)
	p := w.Project(t, "core")
	a, sessionCaller := w.Session(t, ana, p.ID)
	claim(t, w, ana, a.ID, "auth/login.go")
	sec, _, err := w.Auth.CreateIntegrationToken(ctx, w.Admin.P, "ci", auth.ScopeChecksRead)
	if err != nil {
		t.Fatal(err)
	}
	scraper, _, err := w.Auth.CreateIntegrationToken(ctx, w.Admin.P, "scrape", auth.ScopeMetricsRead)
	if err != nil {
		t.Fatal(err)
	}
	foreign := w.ForeignAdmin(t)
	path := "/v1/projects/" + p.ID.String() + "/merge-check"
	body := request("feature/x", "auth/login.go")

	audits, claimRows := count(t, w, "audit_log"), count(t, w, "file_claims")
	res := w.Do(t, "POST", path, sec.Value, body)
	if res.Status != 200 {
		t.Fatalf("integration token: %d %s", res.Status, res.Body)
	}
	var raw map[string]json.RawMessage
	res.JSON(t, &raw)
	if got := slices.Sorted(maps.Keys(raw)); fmt.Sprint(got) != "[conclusion findings findings_omitted session_id summary]" {
		t.Fatalf("keys %v", got)
	}
	var findings []map[string]any
	if err := json.Unmarshal(raw["findings"], &findings); err != nil || len(findings) != 1 {
		t.Fatalf("findings %s", raw["findings"])
	}
	if got := slices.Sorted(maps.Keys(findings[0])); fmt.Sprint(got) != "[intent_id path rule session_id]" {
		t.Fatalf("finding keys %v", got)
	}
	if string(raw["conclusion"]) != `"failure"` || string(raw["session_id"]) != "null" || findings[0]["rule"] != "held" ||
		findings[0]["session_id"] != a.ID.String() || findings[0]["intent_id"] != nil {
		t.Fatalf("body %s", res.Body)
	}
	if count(t, w, "audit_log") != audits || count(t, w, "file_claims") != claimRows {
		t.Fatal("the merge check wrote rows")
	}

	if res := w.Do(t, "POST", path, viewer.Token, body); res.Status != 200 {
		t.Fatalf("viewer: %d %s", res.Status, res.Body)
	}
	for name, c := range map[string]struct {
		token string
		want  int
	}{
		"session token":        {sessionCaller.Token, 403},
		"metrics:read token":   {scraper.Value, 403},
		"another org's admin":  {foreign.Token, 404},
		"no token":             {"", 401},
		"unknown project":      {sec.Value, 404},
		"malformed project ID": {sec.Value, 400},
	} {
		target := path
		switch name {
		case "unknown project":
			target = "/v1/projects/" + uuid.NewString() + "/merge-check"
		case "malformed project ID":
			target = "/v1/projects/nope/merge-check"
		}
		if res := w.Do(t, "POST", target, c.token, body); res.Status != c.want {
			t.Errorf("%s: %d %s, want %d", name, res.Status, res.Body, c.want)
		}
	}

	tooMany := make([]string, mergecheck.MaxFiles+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("f%d", i)
	}
	for name, bad := range map[string]any{
		"unknown field":  `{"head_ref":"main","head_sha":"` + strings.Repeat("c", 40) + `","base_ref":"main","pull_request":1,"files":[],"extra":1}`,
		"empty body":     "",
		"dotdot path":    request("main", "a/../b"),
		"absolute path":  request("main", "/etc/passwd"),
		"control char":   request("main", "a\u001bb"),
		"bad head_ref":   request("a b", "x"),
		"too many files": request("main", tooMany...),
		"files is null":  `{"head_ref":"main","head_sha":"` + strings.Repeat("c", 40) + `","base_ref":"main","pull_request":1,"files":null}`,
		"two objects":    `{}{}`,
	} {
		if res := w.Do(t, "POST", path, sec.Value, bad); res.Status != 400 || res.ErrorCode() != "invalid_request" {
			t.Errorf("%s: %d %s", name, res.Status, res.Body)
		}
	}
	huge := request("main", strings.Repeat("a", 1<<20))
	if res := w.Do(t, "POST", path, sec.Value, huge); res.Status != 413 {
		t.Errorf("over 1 MiB: %d %s", res.Status, res.Body)
	}
}
