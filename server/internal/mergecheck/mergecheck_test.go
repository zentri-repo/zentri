// SPDX-License-Identifier: Apache-2.0

package mergecheck

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/domain"
)

var now = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func validRequest() Request {
	return Request{
		HeadRef:     "zentri/fix-login-0a1b2c3d",
		HeadSHA:     strings.Repeat("a", 40),
		BaseRef:     "main",
		PullRequest: 7,
		Files:       []string{"auth/login.go"},
	}
}

func TestValidateAcceptsAWellFormedRequest(t *testing.T) {
	for _, mut := range []func(*Request){
		func(*Request) {},
		func(r *Request) { r.HeadSHA = strings.Repeat("f", 64) },
		func(r *Request) { r.Files = []string{} },
		func(r *Request) { r.Files = make([]string, MaxFiles); fill(r.Files) },
		func(r *Request) { r.Files = []string{strings.Repeat("a", MaxPathBytes)} },
		func(r *Request) { r.Files = []string{"dir/naïve file.go", "a/.github/x", "a..b/c"} },
		func(r *Request) { r.HeadRef = "feature/x.y_z-1"; r.BaseRef = "release/2026.11" },
		func(r *Request) { r.HeadRef = strings.Repeat("a", MaxRefBytes) },
	} {
		r := validRequest()
		mut(&r)
		if err := r.Validate(); err != nil {
			t.Errorf("%+v: %v", r.HeadRef, err)
		}
	}
}

func fill(files []string) {
	for i := range files {
		files[i] = fmt.Sprintf("f/%d.go", i)
	}
}

func TestValidateRefusesBadInput(t *testing.T) {
	cases := []struct {
		name  string
		mut   func(*Request)
		field string
	}{
		{"no head_ref", func(r *Request) { r.HeadRef = "" }, "head_ref"},
		{"long head_ref", func(r *Request) { r.HeadRef = strings.Repeat("a", MaxRefBytes+1) }, "head_ref"},
		{"head_ref with a space", func(r *Request) { r.HeadRef = "a b" }, "head_ref"},
		{"head_ref with a newline", func(r *Request) { r.HeadRef = "a\nb" }, "head_ref"},
		{"head_ref with ..", func(r *Request) { r.HeadRef = "a..b" }, "head_ref"},
		{"head_ref with a colon", func(r *Request) { r.HeadRef = "a:b" }, "head_ref"},
		{"head_ref ending in .lock", func(r *Request) { r.HeadRef = "a/b.lock" }, "head_ref"},
		{"head_ref with an empty segment", func(r *Request) { r.HeadRef = "a//b" }, "head_ref"},
		{"head_ref starting with a dash", func(r *Request) { r.HeadRef = "-x" }, "head_ref"},
		{"head_ref with @{", func(r *Request) { r.HeadRef = "a@{1}" }, "head_ref"},
		{"head_ref of bad UTF-8", func(r *Request) { r.HeadRef = "a\xffb" }, "head_ref"},
		{"no base_ref", func(r *Request) { r.BaseRef = "" }, "base_ref"},
		{"base_ref with a backslash", func(r *Request) { r.BaseRef = `a\b` }, "base_ref"},
		{"short sha", func(r *Request) { r.HeadSHA = "abc123" }, "head_sha"},
		{"uppercase sha", func(r *Request) { r.HeadSHA = strings.Repeat("A", 40) }, "head_sha"},
		{"no pull request", func(r *Request) { r.PullRequest = 0 }, "pull_request"},
		{"negative pull request", func(r *Request) { r.PullRequest = -1 }, "pull_request"},
		{"no files", func(r *Request) { r.Files = nil }, "files"},
		{"too many files", func(r *Request) { r.Files = make([]string, MaxFiles+1); fill(r.Files) }, "files"},
		{"empty path", func(r *Request) { r.Files = []string{""} }, "files[0]"},
		{"absolute path", func(r *Request) { r.Files = []string{"/etc/passwd"} }, "files[0]"},
		{"dot segment", func(r *Request) { r.Files = []string{"a/./b"} }, "files[0]"},
		{"dotdot segment", func(r *Request) { r.Files = []string{"ok.go", "a/../../b"} }, "files[1]"},
		{"backslash dotdot", func(r *Request) { r.Files = []string{`a\..\b`} }, "files[0]"},
		{"trailing slash", func(r *Request) { r.Files = []string{"a/"} }, "files[0]"},
		{"control character", func(r *Request) { r.Files = []string{"a\x1b[31mb"} }, "files[0]"},
		{"NUL", func(r *Request) { r.Files = []string{"a\x00b"} }, "files[0]"},
		{"bad UTF-8", func(r *Request) { r.Files = []string{"a\xc3"} }, "files[0]"},
		{"long path", func(r *Request) { r.Files = []string{strings.Repeat("a", MaxPathBytes+1)} }, "files[0]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := validRequest()
			tc.mut(&r)
			err := r.Validate()
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.HasPrefix(err.Error(), tc.field+":") {
				t.Fatalf("error %q does not name %s", err, tc.field)
			}
		})
	}
}

// An error names the field and never echoes the value, which is untrusted
// and may hold terminal escapes.
func TestValidateDoesNotEchoTheValue(t *testing.T) {
	r := validRequest()
	r.Files = []string{"evil\x1b]0;pwned\x07"}
	if err := r.Validate(); err == nil || strings.Contains(err.Error(), "pwned") {
		t.Fatalf("error %v", err)
	}
}

func TestParseBranch(t *testing.T) {
	cases := []struct {
		ref     string
		session bool
		suffix  string
	}{
		{"zentri/fix-login-0a1b2c3d", true, "0a1b2c3d"},
		{"zentri/task-ffffffff", true, "ffffffff"},
		{"refs/heads/zentri/task-ffffffff", true, "ffffffff"},
		{"refs/heads/zentri/bad", true, ""},
		{"refs/heads/main", false, ""},
		{"zentri/a-b-c-12345678", true, "12345678"},
		{"zentri/fix-login-0A1B2C3D", true, ""},
		{"zentri/fix-login-0a1b2c3", true, ""},
		{"zentri/0a1b2c3d", true, ""},
		{"zentri/x--0a1b2c3d", true, ""},
		{"zentri/nested/x-0a1b2c3d", true, ""},
		{"zentri/", true, ""},
		{"main", false, ""},
		{"feature/zentri/x-0a1b2c3d", false, ""},
		{"zentrix/x-0a1b2c3d", false, ""},
	}
	for _, tc := range cases {
		b := ParseBranch(tc.ref)
		if b.Session != tc.session || b.Suffix != tc.suffix {
			t.Errorf("%s: got session %v suffix %q, want %v %q", tc.ref, b.Session, b.Suffix, tc.session, tc.suffix)
		}
	}
}

func TestNormalizeFilesDedupesAndMarksUnclaimable(t *testing.T) {
	long := strings.Repeat("a", 2000)
	got := NormalizeFiles([]string{"Auth/Login.go", "auth/login.go", "C:x", "C:x", long, "b.go"}, true)
	want := []File{{"Auth/Login.go", "auth/login.go"}, {"C:x", ""}, {long, ""}, {"b.go", "b.go"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v", got)
	}
	got = NormalizeFiles([]string{"Auth/Login.go", "auth/login.go"}, false)
	if len(got) != 2 {
		t.Fatalf("case-sensitive project folded paths: %v", got)
	}
}

// scene is a project with the branch's session, ana's session, and their
// intents.
type scene struct {
	own, other       Session
	ownInt, otherInt *Intent
}

func newScene() *scene {
	s := &scene{}
	s.otherInt = &Intent{ID: uuid.New(), Status: domain.IntentActive, Class: domain.ClassNew}
	s.other = Session{ID: uuid.New(), UserHandle: "ana", Intent: s.otherInt}
	s.otherInt.SessionID = &s.other.ID
	s.ownInt = &Intent{ID: uuid.New(), Status: domain.IntentActive, Class: domain.ClassNew}
	s.own = Session{ID: uuid.New(), UserHandle: "ben", Intent: s.ownInt}
	s.ownInt.SessionID = &s.own.ID
	return s
}

func (s *scene) facts(files ...string) Facts {
	return Facts{
		Branch:   ParseBranch("zentri/fix-login-" + s.own.ID.String()[28:]),
		Files:    NormalizeFiles(files, false),
		Sessions: []Session{s.own},
		Now:      now,
	}
}

func live(path string, sess Session) Claim {
	return Claim{Path: path, SessionID: sess.ID, UserHandle: sess.UserHandle, IntentID: ownIntent(&sess), ExpiresAt: now.Add(time.Minute)}
}

func rules(v Verdict) string {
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

func TestCheckPassesAFullyClaimedSessionBranch(t *testing.T) {
	s := newScene()
	f := s.facts("auth/login.go", "auth/session.go")
	f.Claims = []Claim{live("auth/login.go", s.own), live("auth/session.go", s.own)}
	v := Decide(f)
	if v.Conclusion != Success || len(v.Findings) != 0 || v.FindingsOmitted != 0 {
		t.Fatalf("got %s %s", v.Conclusion, rules(v))
	}
	if v.SessionID == nil || *v.SessionID != s.own.ID {
		t.Fatalf("session_id %v", v.SessionID)
	}
	if !strings.Contains(v.Summary, "passed") || !strings.Contains(v.Summary, s.own.ID.String()) {
		t.Fatalf("summary %q", v.Summary)
	}
}

// Threat T5: a commit made with --no-verify or with the hook removed still
// meets the server's check. A file the session never claimed fails.
func TestCheckFailsOnUnclaimedFile(t *testing.T) {
	s := newScene()
	f := s.facts("auth/login.go", "auth/session.go")
	f.Claims = []Claim{live("auth/login.go", s.own)}
	v := Decide(f)
	if v.Conclusion != Failure || rules(v) != "unclaimed:auth/session.go" {
		t.Fatalf("got %s %s", v.Conclusion, rules(v))
	}
	got := v.Findings[0]
	if *got.SessionID != s.own.ID || *got.IntentID != s.ownInt.ID {
		t.Fatalf("finding %+v", got)
	}
}

// Claim history counts: a claim the session released or let expire still
// covers its file.
func TestReleasedAndExpiredClaimsCover(t *testing.T) {
	s := newScene()
	f := s.facts("a.go", "b.go")
	released := now.Add(-time.Hour)
	f.Claims = []Claim{
		{Path: "a.go", SessionID: s.own.ID, ReleasedAt: &released, ExpiresAt: now.Add(time.Hour)},
		{Path: "b.go", SessionID: s.own.ID, ExpiresAt: now.Add(-time.Hour)},
	}
	if v := Decide(f); v.Conclusion != Success {
		t.Fatalf("got %s", rules(v))
	}
}

func TestCheckFailsOnAFileAnotherSessionHolds(t *testing.T) {
	s := newScene()
	f := s.facts("auth/login.go")
	f.Claims = []Claim{live("auth/login.go", s.other)}
	v := Decide(f)
	if rules(v) != "unclaimed:auth/login.go held:auth/login.go" {
		t.Fatalf("got %s", rules(v))
	}
	held := v.Findings[1]
	if *held.SessionID != s.other.ID || *held.IntentID != s.otherInt.ID {
		t.Fatalf("held names %+v", held)
	}
	if !strings.Contains(v.Summary, "of ana holds it") {
		t.Fatalf("summary %q", v.Summary)
	}
}

// A file the session claimed and released, which another session now holds,
// is held but not unclaimed.
func TestHeldAfterTheSessionReleased(t *testing.T) {
	s := newScene()
	f := s.facts("a.go")
	released := now.Add(-time.Minute)
	f.Claims = []Claim{
		{Path: "a.go", SessionID: s.own.ID, ReleasedAt: &released, ExpiresAt: now.Add(time.Hour)},
		live("a.go", s.other),
	}
	if got := rules(Decide(f)); got != "held:a.go" {
		t.Fatalf("got %s", got)
	}
}

// Only a live claim holds: a released or expired claim of another session
// does not.
func TestStaleClaimsOfOthersDoNotHold(t *testing.T) {
	s := newScene()
	f := Facts{Branch: ParseBranch("main"), Files: NormalizeFiles([]string{"a.go", "b.go"}, false), Now: now}
	released := now.Add(-time.Minute)
	f.Claims = []Claim{
		{Path: "a.go", SessionID: s.other.ID, ReleasedAt: &released, ExpiresAt: now.Add(time.Hour)},
		{Path: "b.go", SessionID: s.other.ID, ExpiresAt: now},
	}
	if v := Decide(f); v.Conclusion != Success {
		t.Fatalf("got %s", rules(v))
	}
}

func TestDuplicateRule(t *testing.T) {
	cases := []struct {
		name       string
		class      domain.IntentClass
		resolution domain.Resolution
		matched    domain.IntentStatus
		fails      bool
	}{
		{"ran anyway against an active intent", domain.ClassActiveDuplicate, domain.ResolutionRunAnyway, domain.IntentActive, true},
		{"the matched intent is done", domain.ClassActiveDuplicate, domain.ResolutionRunAnyway, domain.IntentDone, false},
		{"the matched intent is abandoned", domain.ClassActiveDuplicate, domain.ResolutionRunAnyway, domain.IntentAbandoned, false},
		{"a fork passes", domain.ClassActiveDuplicate, domain.ResolutionFork, domain.IntentActive, false},
		{"a partial overlap run anyway passes", domain.ClassPartialOverlap, domain.ResolutionRunAnyway, domain.IntentActive, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene()
			s.otherInt.Status = tc.matched
			s.ownInt.Class, s.ownInt.Resolution, s.ownInt.Matched = tc.class, tc.resolution, s.otherInt
			f := s.facts("a.go")
			f.Claims = []Claim{live("a.go", s.own)}
			v := Decide(f)
			if got := v.Conclusion == Failure; got != tc.fails {
				t.Fatalf("got %s %s", v.Conclusion, rules(v))
			}
			if !tc.fails {
				return
			}
			d := v.Findings[0]
			if d.Rule != RuleDuplicate || d.Path != nil || *d.IntentID != s.otherInt.ID || *d.SessionID != s.other.ID {
				t.Fatalf("finding %+v", d)
			}
		})
	}
}

// A duplicate whose matched intent has no live session still names the
// intent, with a null session.
func TestDuplicateOfAnIntentWithoutASession(t *testing.T) {
	s := newScene()
	s.otherInt.SessionID = nil
	s.ownInt.Class, s.ownInt.Resolution, s.ownInt.Matched = domain.ClassActiveDuplicate, domain.ResolutionRunAnyway, s.otherInt
	f := s.facts()
	v := Decide(f)
	if rules(v) != "duplicate:-" || v.Findings[0].SessionID != nil {
		t.Fatalf("got %+v", v.Findings)
	}
}

// A session that runs no intent is checked for claims only.
func TestSessionWithoutAnIntent(t *testing.T) {
	s := newScene()
	s.own.Intent = nil
	f := s.facts("a.go")
	v := Decide(f)
	if rules(v) != "unclaimed:a.go" || v.Findings[0].IntentID != nil {
		t.Fatalf("got %+v", v.Findings)
	}
}

// ADR-0009, section 4: a high-risk decision of the session blocks the merge
// while it waits for review, or stands rejected with no accepted successor
// from the same session.
func TestDecisionRule(t *testing.T) {
	cases := []struct {
		name     string
		status   domain.DecisionStatus
		replaced bool
		fails    string
	}{
		{"waiting for review", domain.DecisionProposed, false, "waits for a lead's review"},
		{"rejected", domain.DecisionRejected, false, "was rejected"},
		{"rejected and replaced", domain.DecisionRejected, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene()
			d := Decision{ID: uuid.New(), Status: tc.status, Replaced: tc.replaced}
			f := s.facts("a.go")
			f.Claims = []Claim{live("a.go", s.own)}
			f.Decisions = []Decision{d}
			v := Decide(f)
			if tc.fails == "" {
				if v.Conclusion != Success {
					t.Fatalf("got %s", rules(v))
				}
				return
			}
			if rules(v) != "decision:-" {
				t.Fatalf("got %s", rules(v))
			}
			got := v.Findings[0]
			if *got.DecisionID != d.ID || *got.SessionID != s.own.ID || *got.IntentID != s.ownInt.ID {
				t.Fatalf("finding %+v", got)
			}
			if !strings.Contains(v.Summary, "`"+d.ID.String()+"` "+tc.fails) {
				t.Fatalf("summary %q", v.Summary)
			}
		})
	}
}

// Decisions are read for the branch's session only. A branch that names no
// session has none to block on.
func TestDecisionRuleNeedsTheSession(t *testing.T) {
	s := newScene()
	f := s.facts()
	f.Sessions = nil
	f.Decisions = []Decision{{ID: uuid.New(), Status: domain.DecisionProposed}}
	if got := rules(Decide(f)); got != "session:-" {
		t.Fatalf("got %s", got)
	}
}

func TestSessionBranchMustNameExactlyOneSession(t *testing.T) {
	s := newScene()
	for name, sessions := range map[string][]Session{"none": nil, "two": {s.own, s.other}} {
		t.Run(name, func(t *testing.T) {
			f := s.facts("a.go")
			f.Sessions = sessions
			f.Claims = []Claim{live("a.go", s.other)}
			v := Decide(f)
			if v.Conclusion != Failure || rules(v) != "session:- held:a.go" || v.SessionID != nil {
				t.Fatalf("got %s %s", v.Conclusion, rules(v))
			}
		})
	}
}

// A ref under zentri/ that does not parse fails, so a session cannot pass as
// a human branch by bending its name.
func TestMalformedSessionBranchFails(t *testing.T) {
	s := newScene()
	f := s.facts("a.go")
	f.Branch = ParseBranch("zentri/Fix-0a1b2c3d")
	f.Sessions = nil
	v := Decide(f)
	if rules(v) != "session:-" || !strings.Contains(v.Summary, "does not have the shape") {
		t.Fatalf("got %s %q", rules(v), v.Summary)
	}
}

func TestHumanBranchIsCheckedForHeldOnly(t *testing.T) {
	s := newScene()
	f := Facts{Branch: ParseBranch("feature/login"), Files: NormalizeFiles([]string{"auth/login.go", "docs/x.md"}, false), Now: now}
	f.Claims = []Claim{live("auth/login.go", s.other)}
	v := Decide(f)
	if rules(v) != "held:auth/login.go" || v.SessionID != nil {
		t.Fatalf("got %s", rules(v))
	}
	if !strings.Contains(v.Summary, "not a Zentri session branch, so only claims held by sessions were checked") {
		t.Fatalf("summary %q", v.Summary)
	}
	f.Claims = nil
	if v := Decide(f); v.Conclusion != Success || !strings.Contains(v.Summary, "only claims held") {
		t.Fatalf("got %s %q", v.Conclusion, v.Summary)
	}
}

// A path that cannot be normalized can never be claimed, so it is unclaimed
// on a session branch and never held.
func TestUnclaimablePathIsUnclaimed(t *testing.T) {
	s := newScene()
	f := s.facts(strings.Repeat("a", 2000), "C:x")
	f.Claims = []Claim{{Path: "", SessionID: s.other.ID, ExpiresAt: now.Add(time.Hour)}}
	v := Decide(f)
	if v.Conclusion != Failure || len(v.Findings) != 2 || v.Findings[0].Rule != RuleUnclaimed || v.Findings[1].Rule != RuleUnclaimed {
		t.Fatalf("got %s", rules(v))
	}
}

func TestFindingsAreCappedAndCounted(t *testing.T) {
	s := newScene()
	files := make([]string, MaxFiles)
	fill(files)
	f := s.facts(files...)
	for _, p := range files {
		f.Claims = append(f.Claims, live(p, s.other))
	}
	v := Decide(f)
	if len(v.Findings) != MaxFindings || v.FindingsOmitted != 2*MaxFiles-MaxFindings {
		t.Fatalf("got %d findings, %d omitted", len(v.Findings), v.FindingsOmitted)
	}
	if len(v.Summary) > MaxSummaryBytes || utf8.RuneCountInString(v.Summary) >= 65535 {
		t.Fatalf("summary is %d bytes", len(v.Summary))
	}
	if !strings.Contains(v.Summary, "more findings are not listed") {
		t.Fatalf("summary does not count the rest: %q", v.Summary[len(v.Summary)-200:])
	}
}

// Long paths fill the summary sooner. It still stays in budget.
func TestSummaryStaysInBudgetWithLongPaths(t *testing.T) {
	s := newScene()
	files := make([]string, MaxFiles)
	for i := range files {
		files[i] = fmt.Sprintf("%s/%d", strings.Repeat("d", MaxPathBytes-10), i)
	}
	v := Decide(s.facts(files...))
	if len(v.Summary) > MaxSummaryBytes {
		t.Fatalf("summary is %d bytes", len(v.Summary))
	}
}

// Paths are untrusted. The summary shows them as code spans, so they cannot
// add Markdown, HTML, links, or mentions.
func TestSummaryQuotesPaths(t *testing.T) {
	s := newScene()
	evil := []string{"a`b.go", "``x``", "<img src=x onerror=alert(1)>.go", "[x](https://e.example)", "@ana.go", " lead.go"}
	v := Decide(s.facts(evil...))
	for _, p := range evil {
		if !strings.Contains(v.Summary, codeSpan(p)) {
			t.Errorf("summary does not quote %q", p)
		}
	}
	cases := map[string]string{
		"a":     "`a`",
		"a`b":   "``a`b``",
		"``x``": "``` ``x`` ```",
		" a":    "`  a `",
	}
	for in, want := range cases {
		if got := codeSpan(in); got != want {
			t.Errorf("codeSpan(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanVerdictHasEmptyFindings(t *testing.T) {
	v := Decide(Facts{Branch: ParseBranch("main"), Now: now})
	if v.Findings == nil || v.Conclusion != Success {
		t.Fatalf("got %+v", v)
	}
}
