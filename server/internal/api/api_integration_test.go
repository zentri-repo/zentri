// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/api"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/kb"
	"zentri.dev/zentri/server/internal/prd"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/runners"
	"zentri.dev/zentri/server/internal/testdb"
	"zentri.dev/zentri/server/internal/triggers"
)

// cast is everyone the authorization walk calls as.
type cast struct {
	w *testdb.World

	admin, lead, owner, eng, requester, viewer testdb.Caller
	own, peer, other, integration, foreign     testdb.Caller

	project, project2  uuid.UUID
	session, peerSess  uuid.UUID
	ownerTokenToRevoke uuid.UUID
	// intent is the owner's, in project, with one PRD revision.
	intent uuid.UUID
	// question and decision come from session S. The question is
	// technical, so its floor is engineer. The decision is high risk and
	// waits for a review.
	question, decision uuid.UUID
	// delivery is the Slack delivery of the question's notice. The owner
	// links a Slack user before the question is asked.
	delivery uuid.UUID
	// trigger is a schedule trigger of the lead's in the project.
	trigger uuid.UUID
	// document is a knowledge base document the owner added to project.
	document uuid.UUID
	// runner serves project; runnerTok is its zt_r_ token.
	runner    uuid.UUID
	runnerTok testdb.Caller
}

func newCast(t *testing.T) *cast {
	t.Helper()
	w := testdb.NewWorld(t)
	c := &cast{w: w, admin: w.Admin}
	c.lead = w.User(t, "lead", domain.RoleLead)
	c.owner = w.User(t, "owner", domain.RoleEngineer)
	c.eng = w.User(t, "eng", domain.RoleEngineer)
	c.requester = w.User(t, "req", domain.RoleRequester)
	c.viewer = w.User(t, "view", domain.RoleViewer)
	one := w.Project(t, "one")
	c.project = one.ID
	c.project2 = w.Project(t, "two").ID

	s, own := w.Session(t, c.owner, c.project)
	p, peer := w.Session(t, c.eng, c.project)
	_, other := w.Session(t, c.eng, c.project2)
	c.session, c.peerSess, c.own, c.peer, c.other = s.ID, p.ID, own, peer, other

	sec, _, err := w.Auth.CreateIntegrationToken(testdb.Ctx(t), w.Admin.P, "ci", auth.ScopeChecksRead)
	if err != nil {
		t.Fatal(err)
	}
	c.integration = w.Caller(t, sec.Value)
	c.foreign = w.ForeignAdmin(t)

	// A second token of the owner's, so revoking it costs the walk nothing.
	inv, err := w.Auth.CreateInvite(testdb.Ctx(t), w.Admin.P, c.owner.P.UserID)
	if err != nil {
		t.Fatal(err)
	}
	r, err := w.Auth.RedeemInvite(testdb.Ctx(t), inv.Code, "spare")
	if err != nil {
		t.Fatal(err)
	}
	c.ownerTokenToRevoke = r.TokenInfo.ID

	// The owner's intent. Registering it starts a second session of the
	// owner's, which no path in the walk names.
	reg, err := w.Intents.Register(testdb.Ctx(t), c.owner.P, one, intents.RegisterInput{
		Input: intents.Input{Prompt: "walk the authorization table for intents"}})
	if err != nil || !reg.Registered {
		t.Fatalf("register: %+v %v", reg, err)
	}
	c.intent = reg.Intent.ID
	linkSlack(t, w, slackBot(t, w), c.owner, "T0WALK:U0OWNER")
	if _, err := w.PRD.Update(testdb.Ctx(t), w.Caller(t, reg.Token).P, reg.Session.ID,
		prd.Input{Title: "Walk", Body: "# Goal\nWalk the table."}); err != nil {
		t.Fatalf("prd: %v", err)
	}
	q, err := w.Questions.Ask(testdb.Ctx(t), own.P, s.ID, questions.Input{
		Text: "Should the walk cover every route?", Kind: domain.QuestionTechnical})
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	c.question = q.Question.ID
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT id FROM slack_deliveries`).Scan(&c.delivery); err != nil {
		t.Fatalf("the question's Slack delivery: %v", err)
	}
	d, err := w.Decisions.Propose(testdb.Ctx(t), own.P, s.ID, decisions.Input{
		Title: "Walk the table", Context: "Routes grow.", Decision: "Walk every route.",
		Consequences: "Slower tests.", Risk: domain.RiskHigh})
	if err != nil || d.Status != domain.DecisionProposed {
		t.Fatalf("propose: %+v %v", d, err)
	}
	c.decision = d.ID
	c.trigger = c.newTrigger(t, "walk")
	c.document = c.newDocument(t, "walk")
	c.runner, c.runnerTok = c.newRunner(t, "walk")
	// A pending pull request for session S, so its ack path names a row.
	if _, err := w.Owner.Exec(testdb.Ctx(t), `
		INSERT INTO run_pull_requests (session_id, org_id, project_id, intent_id, branch, outcome, status,
			attempts, next_attempt_at, created_at)
		SELECT s.id, p.org_id, s.project_id, $2, $3, 'done', 'pending', 0, now(), now()
		FROM sessions s JOIN projects p ON p.id = s.project_id WHERE s.id = $1`, c.session, c.intent, "zentri/walk-"+c.session.String()[28:]); err != nil {
		t.Fatalf("the session's pull request: %v", err)
	}
	return c
}

// newRunner registers a runner on the cast's project.
func (c *cast) newRunner(t *testing.T, name string) (uuid.UUID, testdb.Caller) {
	t.Helper()
	reg, err := c.w.Runners.Register(testdb.Ctx(t), c.admin.P, runners.RegisterInput{Name: name,
		Agents: []domain.AgentKind{domain.AgentClaude}, ProjectIDs: []uuid.UUID{c.project}, Providers: []string{"team"}})
	if err != nil {
		t.Fatal(err)
	}
	return reg.Runner.ID, c.w.Caller(t, reg.Token)
}

// newDocument adds a knowledge base document of the owner's to the cast's
// project.
func (c *cast) newDocument(t *testing.T, title string) uuid.UUID {
	t.Helper()
	p, err := c.w.Projects.Get(testdb.Ctx(t), c.project)
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.w.Context.Add(testdb.Ctx(t), c.owner.P, p.OrgID, p.ID, kb.Input{Title: title, Body: "Walk the table."})
	if err != nil {
		t.Fatal(err)
	}
	return d.ID
}

// newTrigger makes a disabled schedule trigger in the cast's project.
func (c *cast) newTrigger(t *testing.T, name string) uuid.UUID {
	t.Helper()
	p, err := c.w.Projects.Get(testdb.Ctx(t), c.project)
	if err != nil {
		t.Fatal(err)
	}
	expr, off := "0 3 * * *", false
	tr, err := c.w.Triggers.Create(testdb.Ctx(t), c.lead.P, p, triggers.CreateInput{Kind: domain.TriggerSchedule,
		Name: name, Prompt: "Walk the authorization table", Schedule: &expr, Enabled: &off})
	if err != nil {
		t.Fatal(err)
	}
	return tr.ID
}

func (c *cast) path(rt api.Route) string {
	return strings.NewReplacer(
		"{user_id}", c.owner.P.UserID.String(),
		"{token_id}", c.ownerTokenToRevoke.String(),
		"{project_id}", c.project.String(),
		"{session_id}", c.session.String(),
		"{intent_id}", c.intent.String(),
		"{question_id}", c.question.String(),
		"{decision_id}", c.decision.String(),
		"{delivery_id}", c.delivery.String(),
		"{trigger_id}", c.trigger.String(),
		"{document_id}", c.document.String(),
		"{runner_id}", c.runner.String(),
		"{agent}", string(domain.AgentClaude),
	).Replace(rt.Pattern)
}

// TestAuthorizationEveryRoute calls every authenticated route as every kind
// of caller and checks the answer against the expected table. POST bodies
// carry an unknown field, so an allowed call stops at 400 after the
// authorization decision and changes nothing. Path IDs name resources in
// the default org. Columns:
//
//	A admin   L lead       O engineer who owns session S   E engineer who owns peer session P
//	R requester  V viewer  s session S's token   p session P's token (same project)
//	x a session token in another project   I integration token   F admin of another org
func TestAuthorizationEveryRoute(t *testing.T) {
	c := newCast(t)
	callers := []struct {
		col string
		who testdb.Caller
	}{
		{"A", c.admin}, {"L", c.lead}, {"O", c.owner}, {"E", c.eng}, {"R", c.requester}, {"V", c.viewer},
		{"s", c.own}, {"p", c.peer}, {"x", c.other}, {"I", c.integration}, {"F", c.foreign},
	}
	//                            A L O E R V s p x I F
	expect := map[string]string{
		"getMe":                  "1 1 1 1 1 1 1 1 1 1 1",
		"getServer":              "1 1 1 1 1 1 0 0 0 0 1",
		"createUser":             "1 0 0 0 0 0 0 0 0 0 1",
		"listUsers":              "1 1 0 0 0 0 0 0 0 0 1",
		"createInvite":           "1 0 0 0 0 0 0 0 0 0 0",
		"setUserSkillLevel":      "1 0 1 0 0 0 0 0 0 0 0",
		"listTokens":             "1 1 1 1 1 1 0 0 0 0 1",
		"revokeToken":            "1 0 1 0 0 0 0 0 0 0 0",
		"createIntegrationToken": "1 0 0 0 0 0 0 0 0 0 1",
		"createProject":          "1 1 0 0 0 0 0 0 0 0 1",
		"listProjects":           "1 1 1 1 1 1 0 0 0 0 1",
		"getProject":             "1 1 1 1 1 1 1 1 0 0 0",
		"updateProject":          "1 1 0 0 0 0 0 0 0 0 0",
		"createSession":          "1 1 1 1 0 0 0 0 0 0 0",
		"listSessions":           "1 1 1 1 1 1 1 1 0 0 0",
		"listProjectClaims":      "1 1 1 1 1 1 1 1 0 0 0",
		"runMergeCheck":          "1 1 1 1 1 1 0 0 0 1 0",
		"getSession":             "1 1 1 1 1 1 1 1 0 0 0",
		"getSessionRetro":        "1 1 1 0 0 0 0 0 0 0 0",
		"setSessionStatus":       "1 0 1 0 0 0 1 0 0 0 0",
		"heartbeatSession":       "0 0 1 0 0 0 1 0 0 0 0",
		"refreshSessionToken":    "0 0 0 0 0 0 1 1 1 0 0",
		"requestClaims":          "0 0 0 0 0 0 1 0 0 0 0",
		"listSessionClaims":      "1 1 1 1 1 1 1 1 0 0 0",
		"releaseClaims":          "1 0 1 0 0 0 1 0 0 0 0",
		"listNotices":            "1 0 1 0 0 0 1 0 0 0 0",
		"ackNotices":             "0 0 1 0 0 0 1 0 0 0 0",
		"postNote":               "0 0 0 0 0 0 1 0 0 0 0",
		"submitPlan":             "0 0 0 0 0 0 1 0 0 0 0",
		"createSnapshot":         "0 0 0 0 0 0 1 0 0 0 0",
		"getSessionDiff":         "1 1 1 1 1 1 1 1 0 0 0",
		"getSessionReport":       "1 1 1 1 1 1 1 0 0 0 0",
		// What went into a session reads like its report: people in the
		// org and the session itself, never a peer (ADR-0024, F2).
		"getSessionContextUsage": "1 1 1 1 1 1 1 0 0 0 0",
		"checkIntent":            "1 1 1 1 1 0 0 0 0 0 0",
		"registerIntent":         "1 1 1 1 1 0 0 0 0 0 0",
		"listIntents":            "1 1 1 1 1 1 1 1 0 0 0",
		"getIntent":              "1 1 1 1 1 1 1 1 0 0 0",
		"setIntentStatus":        "1 1 1 0 0 0 0 0 0 0 0",
		"startIntent":            "1 1 1 0 0 0 0 0 0 0 0",
		"getIntentThresholds":    "1 1 1 1 1 1 0 0 0 0 0",
		"setIntentThresholds":    "1 1 0 0 0 0 0 0 0 0 0",
		"getProjectRouter":       "1 1 1 1 1 1 0 0 0 0 0",
		"setProjectRouter":       "1 1 0 0 0 0 0 0 0 0 0",
		"listUserNotices":        "1 1 1 1 1 1 0 0 0 0 1",
		"ackUserNotices":         "1 1 1 1 1 1 0 0 0 0 1",
		"askQuestion":            "0 0 0 0 0 0 1 0 0 0 0",
		"getQuestion":            "1 1 1 1 1 1 1 0 0 0 0",
		"answerQuestion":         "1 1 1 1 0 0 0 0 0 0 0",
		"listQuestions":          "1 1 1 1 1 1 0 0 0 0 0",
		"proposeDecision":        "0 0 0 0 0 0 1 0 0 0 0",
		"listDecisions":          "1 1 1 1 1 1 1 1 0 0 0",
		"getDecision":            "1 1 1 1 1 1 1 1 0 0 0",
		"reviewDecision":         "1 1 0 0 0 0 0 0 0 0 0",
		"updatePRD":              "0 0 0 0 0 0 1 0 0 0 0",
		"getPRD":                 "1 1 1 1 1 1 1 1 0 0 0",
		"getProjectStats":        "1 1 1 1 1 1 0 0 0 0 0",
		"mcpConnect":             "0 0 0 0 0 0 1 1 1 0 0",
		"getMetrics":             "1 0 0 0 0 0 0 0 0 0 1",
		// The Slack bot's own routes need its scope, so no caller here
		// reaches them.
		"createMySlackLinkCode": "1 1 1 1 1 1 0 0 0 0 1",
		"createSlackLinkCode":   "1 0 0 0 0 0 0 0 0 0 0",
		"getMySlackLink":        "1 1 1 1 1 1 0 0 0 0 1",
		"deleteMySlackLink":     "1 1 1 1 1 1 0 0 0 0 1",
		"deleteSlackLink":       "1 0 0 0 0 0 0 0 0 0 0",
		"createSlackLink":       "0 0 0 0 0 0 0 0 0 0 0",
		"leaseSlackDeliveries":  "0 0 0 0 0 0 0 0 0 0 0",
		"ackSlackDelivery":      "0 0 0 0 0 0 0 0 0 0 0",
		// The license covers the whole coordinator, so any org's admin
		// installs it.
		"getLicense":     "1 0 0 0 0 0 0 0 0 0 1",
		"installLicense": "1 0 0 0 0 0 0 0 0 0 1",
		// Leads define triggers and anyone in the org reads them. The bot
		// alone passes on Slack messages (ADR-0021).
		"createTrigger":           "1 1 0 0 0 0 0 0 0 0 0",
		"listTriggers":            "1 1 1 1 1 1 0 0 0 0 0",
		"getTrigger":              "1 1 1 1 1 1 0 0 0 0 0",
		"updateTrigger":           "1 1 0 0 0 0 0 0 0 0 0",
		"deleteTrigger":           "1 1 0 0 0 0 0 0 0 0 0",
		"postSlackTriggerMessage": "0 0 0 0 0 0 0 0 0 0 0",
		// Leads set auto-merge eligibility, which reads like the merge
		// check. Only CI's budgets:report token reports metrics (ADR-0022).
		"getAutomerge":        "1 1 1 1 1 1 0 0 0 0 0",
		"updateAutomerge":     "1 1 0 0 0 0 0 0 0 0 0",
		"runAutomergeCheck":   "1 1 1 1 1 1 0 0 0 1 0",
		"reportBudgetResults": "0 0 0 0 0 0 0 0 0 0 0",
		// An admin registers runners; a runner's own routes take only its
		// zt_r_ token, which TestRunnerTokenWalk walks. Dispatching takes
		// what starting an intent takes (ADR-0019).
		"createRunner":           "1 0 0 0 0 0 0 0 0 0 1",
		"listRunners":            "1 1 1 1 1 1 0 0 0 0 1",
		"retireRunner":           "1 0 0 0 0 0 0 0 0 0 0",
		"reportRunnerProviders":  "0 0 0 0 0 0 0 0 0 0 0",
		"setRunnerMapping":       "1 1 1 1 0 0 0 0 0 0 0",
		"leaseRun":               "0 0 0 0 0 0 0 0 0 0 0",
		"heartbeatRun":           "0 0 0 0 0 0 0 0 0 0 0",
		"finishRun":              "0 0 0 0 0 0 0 0 0 0 0",
		"dispatchIntent":         "1 1 1 0 0 0 0 0 0 0 0",
		"getDispatchSettings":    "1 1 1 1 1 1 0 0 0 0 0",
		"updateDispatchSettings": "1 1 0 0 0 0 0 0 0 0 0",
		// Only the GitHub App's runs:pr token opens runner pull requests
		// (ADR-0019, D3) and reports what happens to them (ADR-0025).
		"leaseRunPullRequests":      "0 0 0 0 0 0 0 0 0 0 0",
		"ackRunPullRequest":         "0 0 0 0 0 0 0 0 0 0 0",
		"recordRunPullRequestEvent": "0 0 0 0 0 0 0 0 0 0 0",
		// Every session of the project searches the knowledge base. People
		// read it, engineers add to it, and a document's author or a lead
		// removes it (ADR-0024). The document is the owner's.
		"searchContext":         "1 1 1 1 1 1 1 1 0 0 0",
		"listContextDocuments":  "1 1 1 1 1 1 0 0 0 0 0",
		"addContextDocument":    "1 1 1 1 0 0 0 0 0 0 0",
		"getContextDocument":    "1 1 1 1 1 1 0 0 0 0 0",
		"removeContextDocument": "1 1 1 0 0 0 0 0 0 0 0",
	}
	withLicense := newLicensed(t, c.w, nil)

	seen := map[string]bool{}
	for _, rt := range api.Routes() {
		if rt.Action == "" || browserPage(rt) {
			continue
		}
		seen[rt.OperationID] = true
		// Each caller spends one request per route. A tenth of a second
		// refills one user-token request, so the walk never trips a limit.
		c.w.Clock.Advance(100 * time.Millisecond)
		row, ok := expect[rt.OperationID]
		if !ok {
			t.Errorf("%s %s (%s) has no row in the expected table", rt.Method, rt.Pattern, rt.OperationID)
			continue
		}
		cells := strings.Fields(row)
		if len(cells) != len(callers) {
			t.Fatalf("%s: %d cells, want %d", rt.OperationID, len(cells), len(callers))
		}
		for i, cl := range callers {
			var body any
			if rt.Method == http.MethodPost || rt.Method == http.MethodPut || rt.Method == http.MethodPatch {
				body = `{"__invalid__":1}`
			}
			var res testdb.Response
			switch rt.Action {
			case auth.LicenseRead, auth.LicenseInstall:
				raw, _ := body.(string)
				res = withLicense.do(t, rt.Method, cl.who.Token, []byte(raw))
			case auth.TriggersDelete:
				// A delete that is allowed deletes, so each caller gets
				// its own trigger.
				id := c.newTrigger(t, fmt.Sprintf("del-%d", i))
				res = c.w.Do(t, rt.Method, "/v1/triggers/"+id.String(), cl.who.Token, body)
			case auth.ContextRemove:
				// An allowed remove removes, so each caller gets its own
				// document.
				id := c.newDocument(t, fmt.Sprintf("remove %d", i))
				res = c.w.Do(t, rt.Method, "/v1/projects/"+c.project.String()+"/context/"+id.String(), cl.who.Token, body)
			case auth.RunnersDelete:
				id, _ := c.newRunner(t, fmt.Sprintf("del-%d", i))
				res = c.w.Do(t, rt.Method, "/v1/runners/"+id.String(), cl.who.Token, body)
			default:
				res = c.w.Do(t, rt.Method, c.path(rt), cl.who.Token, body)
			}
			allowed := res.Status != 401 && res.Status != 403 && res.Status != 404 && res.Status < 500
			switch {
			case res.Status == 401 || res.Status == 429 || res.Status >= 500:
				t.Errorf("%s as %s: status %d %s", rt.OperationID, cl.col, res.Status, res.Body)
			case cells[i] == "1" && !allowed:
				t.Errorf("%s as %s: status %d %s, want allowed", rt.OperationID, cl.col, res.Status, res.Body)
			case cells[i] == "0":
				want := http.StatusForbidden
				if cl.col == "F" && strings.Contains(rt.Pattern, "{") {
					// The path names a resource in another org. That reads
					// as missing, so IDs cannot be probed across orgs.
					want = http.StatusNotFound
				}
				if res.Status != want {
					t.Errorf("%s as %s: status %d %s, want %d", rt.OperationID, cl.col, res.Status, res.Body, want)
				}
			}
		}
	}
	for op := range expect {
		if !seen[op] {
			t.Errorf("expected table names %s, which is not a route", op)
		}
	}

	// Every action in the authorization table is reachable through a route.
	routed := map[auth.Action]bool{}
	for _, rt := range api.Routes() {
		routed[rt.Action] = true
	}
	for _, a := range auth.Actions() {
		if !routed[a] {
			t.Errorf("action %s has no route", a)
		}
	}
}

// browserPage reports a route that takes only the cookie of a browser session
// (ADR-0028). TestBearerTokensDoNotSignInPages walks those.
func browserPage(rt api.Route) bool { return strings.HasPrefix(rt.Pattern, "/connect") }

// TestBearerTokensDoNotSignInPages calls every page as each kind of caller,
// with a bearer token. A page treats them all as signed out.
func TestBearerTokensDoNotSignInPages(t *testing.T) {
	c := newCast(t)
	h := http.Header{"Origin": {"https://example.com"}, "Content-Type": {"application/x-www-form-urlencoded"}}
	pages := 0
	for _, rt := range api.Routes() {
		if rt.Action == "" || !browserPage(rt) {
			continue
		}
		pages++
		want := http.StatusOK
		if rt.Method == http.MethodPost {
			want = http.StatusUnauthorized
		}
		for name, who := range map[string]testdb.Caller{"admin": c.admin, "engineer": c.eng, "session": c.own,
			"integration": c.integration, "runner": c.runnerTok} {
			res := c.w.DoHeader(t, rt.Method, rt.Pattern, who.Token, h, "")
			if res.Status != want || !strings.Contains(string(res.Body), "Invite code") {
				t.Errorf("%s as %s: status %d, want %d with the sign-in form", rt.OperationID, name, res.Status, want)
			}
		}
	}
	if pages != 3 {
		t.Errorf("walked %d pages, want 3", pages)
	}
}

// TestRunnerTokenWalk calls every route with a runner token. It reaches its
// own runner's four routes and nothing else; another runner's are 403.
func TestRunnerTokenWalk(t *testing.T) {
	c := newCast(t)
	_, otherTok := c.newRunner(t, "other")
	own := map[auth.Action]bool{auth.RunnerLease: true, auth.RunnerHeartbeat: true,
		auth.RunnerReport: true, auth.RunnerProvidersReport: true}
	for _, rt := range api.Routes() {
		if rt.Action == "" || browserPage(rt) {
			continue
		}
		c.w.Clock.Advance(100 * time.Millisecond)
		var body any
		if rt.Method == http.MethodPost || rt.Method == http.MethodPut || rt.Method == http.MethodPatch {
			body = `{"__invalid__":1}`
		}
		res := c.w.Do(t, rt.Method, c.path(rt), c.runnerTok.Token, body)
		allowed := res.Status != 401 && res.Status != 403 && res.Status != 404 && res.Status < 500
		if own[rt.Action] != allowed {
			t.Errorf("%s as its runner: status %d %s, want allowed=%v", rt.OperationID, res.Status, res.Body, own[rt.Action])
		}
		if own[rt.Action] {
			if res := c.w.Do(t, rt.Method, c.path(rt), otherTok.Token, body); res.Status != http.StatusForbidden {
				t.Errorf("%s as another runner: status %d %s, want 403", rt.OperationID, res.Status, res.Body)
			}
		}
	}
}

func TestSessionTokenCannotTouchOtherSession(t *testing.T) {
	c := newCast(t)
	sid := c.session.String()
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/v1/sessions/" + sid + "/claims", map[string]any{"paths": []string{"a.go"}}},
		{"POST", "/v1/sessions/" + sid + "/claims/release", map[string]any{"all": true}},
		{"GET", "/v1/sessions/" + sid + "/notices", nil},
		{"POST", "/v1/sessions/" + sid + "/notices/ack", map[string]any{"ids": []uuid.UUID{uuid.Must(uuid.NewV7())}}},
		{"POST", "/v1/sessions/" + sid + "/status", map[string]any{"status": "done"}},
		{"POST", "/v1/sessions/" + sid + "/heartbeat", nil},
		{"GET", "/v1/sessions/" + sid + "/context-usage", nil},
	} {
		if res := c.w.Do(t, tc.method, tc.path, c.peer.Token, tc.body); res.Status != http.StatusForbidden {
			t.Errorf("peer %s %s: status %d %s, want 403", tc.method, tc.path, res.Status, res.Body)
		}
	}

	// A peer sees a summary of the session, without its owner's user ID.
	res := c.w.Do(t, "GET", "/v1/sessions/"+sid, c.peer.Token, nil)
	var summary map[string]any
	res.JSON(t, &summary)
	if res.Status != 200 || summary["user_id"] != nil || summary["user_handle"] != "owner" {
		t.Fatalf("peer view of the session: %d %s, want a summary", res.Status, res.Body)
	}
	res = c.w.Do(t, "GET", "/v1/projects/"+c.project.String()+"/sessions", c.peer.Token, nil)
	var list struct {
		Sessions []map[string]any `json:"sessions"`
	}
	res.JSON(t, &list)
	for _, s := range list.Sessions {
		if s["user_id"] != nil {
			t.Fatalf("peer session list leaks user_id: %s", res.Body)
		}
	}

	// The session is unchanged and still claims for itself.
	res = c.w.Do(t, "POST", "/v1/sessions/"+sid+"/claims", c.own.Token, map[string]any{"paths": []string{"a.go"}})
	if res.Status != 200 || !strings.Contains(string(res.Body), `"path":"a.go"`) {
		t.Fatalf("own claim: %d %s", res.Status, res.Body)
	}
}

func TestOtherOrgsSeeNothing(t *testing.T) {
	c := newCast(t)
	f := c.foreign.Token
	for _, path := range []string{
		"/v1/projects/" + c.project.String(),
		"/v1/projects/" + c.project.String() + "/sessions",
		"/v1/projects/" + c.project.String() + "/claims",
		"/v1/sessions/" + c.session.String(),
		"/v1/sessions/" + c.session.String() + "/claims",
		"/v1/sessions/" + c.session.String() + "/notices",
		"/v1/sessions/" + c.session.String() + "/diff",
		"/v1/projects/" + c.project.String() + "/intents",
		"/v1/projects/" + c.project.String() + "/intent-thresholds",
		"/v1/projects/" + c.project.String() + "/router",
		"/v1/intents/" + c.intent.String(),
	} {
		if res := c.w.Do(t, "GET", path, f, nil); res.Status != http.StatusNotFound {
			t.Errorf("foreign GET %s: %d, want 404", path, res.Status)
		}
	}
	// Probing a missing ID looks the same as probing another org's.
	if res := c.w.Do(t, "GET", "/v1/projects/"+uuid.Must(uuid.NewV7()).String(), f, nil); res.Status != http.StatusNotFound {
		t.Errorf("missing project: %d", res.Status)
	}
	for _, path := range []string{"/v1/projects", "/v1/users", "/v1/tokens"} {
		res := c.w.Do(t, "GET", path, f, nil)
		if res.Status != 200 {
			t.Fatalf("foreign GET %s: %d", path, res.Status)
		}
		for _, leak := range []string{c.project.String(), c.owner.P.UserID.String(), c.admin.P.TokenID.String()} {
			if strings.Contains(string(res.Body), leak) {
				t.Errorf("foreign GET %s leaks %s", path, leak)
			}
		}
	}
}

func TestClaimConflictOverHTTP(t *testing.T) {
	c := newCast(t)
	var digest string
	claim := func(tok testdb.Caller, sess uuid.UUID, paths ...string) (granted, denied []map[string]any) {
		t.Helper()
		res := c.w.Do(t, "POST", fmt.Sprintf("/v1/sessions/%s/claims", sess), tok.Token, map[string]any{"paths": paths})
		if res.Status != 200 {
			t.Fatalf("claim: %d %s", res.Status, res.Body)
		}
		var out struct {
			Granted []map[string]any `json:"granted"`
			Denied  []map[string]any `json:"denied"`
			Digest  *string          `json:"digest"`
		}
		res.JSON(t, &out)
		digest = ""
		if out.Digest != nil {
			if *out.Digest == "" {
				t.Fatalf("claim response sent an empty digest: %s", res.Body)
			}
			digest = *out.Digest
		}
		return out.Granted, out.Denied
	}
	if g, _ := claim(c.own, c.session, "cmd/main.go", "README.md"); len(g) != 2 || digest != "" {
		t.Fatalf("first claim granted %v, digest %q", g, digest)
	}
	g, d := claim(c.peer, c.peerSess, "README.md", "go.mod")
	if len(g) != 1 || len(d) != 1 || d[0]["path"] != "README.md" {
		t.Fatalf("second claim: granted %v, denied %v", g, d)
	}
	holder, _ := d[0]["holder"].(map[string]any)
	if holder["session_id"] != c.session.String() || holder["user_handle"] != "owner" {
		t.Fatalf("holder = %v", holder)
	}
	if _, ok := holder["intent_summary"]; ok {
		t.Fatalf("holder without an intent shows intent_summary: %v", holder)
	}
	// The denial reaches the requester in the same response.
	if want := "Zentri notices:\n- README.md is held by @owner's session. Do not write it another way."; digest != want {
		t.Fatalf("digest = %q, want %q", digest, want)
	}

	res := c.w.Do(t, "GET", "/v1/sessions/"+c.session.String()+"/notices?unacked=true", c.own.Token, nil)
	var ns struct {
		Notices []struct {
			ID   uuid.UUID `json:"id"`
			Kind string    `json:"kind"`
		} `json:"notices"`
	}
	res.JSON(t, &ns)
	if res.Status != 200 || len(ns.Notices) != 1 || ns.Notices[0].Kind != "claim_conflict" {
		t.Fatalf("holder notices: %d %s", res.Status, res.Body)
	}
	res = c.w.Do(t, "POST", "/v1/sessions/"+c.session.String()+"/notices/ack", c.own.Token,
		map[string]any{"ids": []uuid.UUID{ns.Notices[0].ID}})
	if res.Status != 200 || !strings.Contains(string(res.Body), `"acked":1`) {
		t.Fatalf("ack: %d %s", res.Status, res.Body)
	}
	res = c.w.Do(t, "GET", "/v1/sessions/"+c.session.String()+"/notices?unacked=true", c.own.Token, nil)
	if !strings.Contains(string(res.Body), `"notices":[]`) {
		t.Fatalf("after ack: %s", res.Body)
	}

	res = c.w.Do(t, "POST", "/v1/sessions/"+c.session.String()+"/status", c.own.Token, map[string]any{"status": "running"})
	if res.Status != 200 {
		t.Fatalf("running: %d %s", res.Status, res.Body)
	}
	res = c.w.Do(t, "POST", "/v1/sessions/"+c.session.String()+"/status", c.own.Token, map[string]any{"status": "done"})
	if res.Status != 200 {
		t.Fatalf("done: %d %s", res.Status, res.Body)
	}
	// Ending the session released README.md and revoked the session's token.
	if g, _ := claim(c.peer, c.peerSess, "README.md"); len(g) != 1 {
		t.Fatalf("after the holder ended: granted %v", g)
	}
	if res := c.w.Do(t, "GET", "/v1/me", c.own.Token, nil); res.Status != http.StatusUnauthorized {
		t.Fatalf("ended session's token: %d, want 401", res.Status)
	}
}

func TestHeartbeatActivityAndDigest(t *testing.T) {
	c := newCast(t)
	hbPath := "/v1/sessions/" + c.session.String() + "/heartbeat"
	type hbResponse struct {
		Session struct {
			Activity *string `json:"activity"`
		} `json:"session"`
		Digest *string `json:"digest"`
	}
	beat := func(body any) hbResponse {
		t.Helper()
		res := c.w.Do(t, "POST", hbPath, c.own.Token, body)
		if res.Status != http.StatusOK {
			t.Fatalf("heartbeat %v: %d %s", body, res.Status, res.Body)
		}
		var out hbResponse
		res.JSON(t, &out)
		return out
	}
	activity := func(r hbResponse) string {
		if r.Session.Activity == nil {
			return "<null>"
		}
		return *r.Session.Activity
	}

	if r := beat(nil); activity(r) != "<null>" || r.Digest != nil {
		t.Fatalf("empty heartbeat: activity %s, digest %v", activity(r), r.Digest)
	}
	if r := beat(map[string]any{"activity": "fixing\n the\tparser"}); activity(r) != "fixing the parser" {
		t.Fatalf("activity = %s, want one clean line", activity(r))
	}
	if r := beat(map[string]any{}); activity(r) != "fixing the parser" {
		t.Fatalf("a heartbeat without activity changed it to %s", activity(r))
	}
	if r := beat(map[string]any{"activity": strings.Repeat("é", 120)}); activity(r) != strings.Repeat("é", 120) {
		t.Fatalf("120 characters: activity = %s", activity(r))
	}
	res := c.w.Do(t, "POST", hbPath, c.own.Token, map[string]any{"activity": strings.Repeat("é", 121)})
	if res.Status != http.StatusBadRequest || res.ErrorCode() != "invalid_request" {
		t.Fatalf("121 characters: %d %s, want 400", res.Status, res.Body)
	}

	// Another session in the project sees the activity in the summary view.
	beat(map[string]any{"activity": "reviewing the claims table"})
	res = c.w.Do(t, "GET", "/v1/projects/"+c.project.String()+"/sessions", c.peer.Token, nil)
	var list struct {
		Sessions []map[string]any `json:"sessions"`
	}
	res.JSON(t, &list)
	found := false
	for _, s := range list.Sessions {
		if s["id"] == c.session.String() {
			found = true
			if _, full := s["user_id"]; full || s["activity"] != "reviewing the claims table" {
				t.Fatalf("peer's view of the session = %v, want the summary with its activity", s)
			}
		}
	}
	if res.Status != http.StatusOK || !found {
		t.Fatalf("list: %d %s", res.Status, res.Body)
	}

	// The digest comes only when asked for.
	if res := c.w.Do(t, "POST", "/v1/sessions/"+c.session.String()+"/claims", c.own.Token,
		map[string]any{"paths": []string{"go.mod"}}); res.Status != http.StatusOK {
		t.Fatalf("claim: %d %s", res.Status, res.Body)
	}
	if res := c.w.Do(t, "POST", "/v1/sessions/"+c.peerSess.String()+"/claims", c.peer.Token,
		map[string]any{"paths": []string{"go.mod"}}); res.Status != http.StatusOK {
		t.Fatalf("peer claim: %d %s", res.Status, res.Body)
	}
	if r := beat(nil); r.Digest != nil {
		t.Fatalf("digest without asking: %q", *r.Digest)
	}
	r := beat(map[string]any{"digest": true})
	if r.Digest == nil || !strings.Contains(*r.Digest, "@eng's session asked for go.mod, which you hold.") {
		t.Fatalf("digest = %v, want the holder's conflict line", r.Digest)
	}
	if r := beat(map[string]any{"digest": true}); r.Digest != nil {
		t.Fatalf("second digest = %q, want none once delivered", *r.Digest)
	}
	if r := beat(map[string]any{"activity": ""}); activity(r) != "<null>" {
		t.Fatalf("empty activity left %s, want it cleared", activity(r))
	}
}
