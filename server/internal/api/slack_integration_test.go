// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/kb"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/ratelimit"
	"zentri.dev/zentri/server/internal/runners"
	"zentri.dev/zentri/server/internal/slack"
	"zentri.dev/zentri/server/internal/testdb"
)

// slackBot issues the bot's integration token, with its one scope, in the
// default org. The token is made at run time.
func slackBot(t *testing.T, w *testdb.World) testdb.Caller {
	t.Helper()
	sec, _, err := w.Auth.CreateIntegrationToken(testdb.Ctx(t), w.Admin.P, "slack", auth.ScopeSlackActAsVerifiedUser)
	if err != nil {
		t.Fatal(err)
	}
	return w.Caller(t, sec.Value)
}

// asSlack sends a request with token and the Slack user header.
func asSlack(t *testing.T, w *testdb.World, token, who, method, path string, body any) testdb.Response {
	t.Helper()
	return w.DoHeader(t, method, path, token, http.Header{slack.HeaderUser: {who}}, body)
}

// mintCode mints a link code for user over REST.
func mintCode(t *testing.T, w *testdb.World, user testdb.Caller) slack.LinkCode {
	t.Helper()
	res := w.Do(t, "POST", "/v1/me/slack-link-code", user.Token, nil)
	wantStatus(t, res, http.StatusCreated, "")
	var lc slack.LinkCode
	res.JSON(t, &lc)
	return lc
}

// linkSlack links user to the Slack user who, the way a person does: a code
// from the CLI, redeemed through the bot.
func linkSlack(t *testing.T, w *testdb.World, bot, user testdb.Caller, who string) {
	t.Helper()
	res := asSlack(t, w, bot.Token, who, "POST", "/v1/integrations/slack/links",
		map[string]any{"code": mintCode(t, w, user).Code})
	wantStatus(t, res, http.StatusCreated, "")
}

// pendingDecision has an agent of proposer propose a high-risk decision,
// which waits for a lead's review.
func pendingDecision(t *testing.T, w *testdb.World, proposer testdb.Caller, projectID uuid.UUID) uuid.UUID {
	t.Helper()
	s, agent := w.Session(t, proposer, projectID)
	d, err := w.Decisions.Propose(testdb.Ctx(t), agent.P, s.ID, decisions.Input{
		Title: "Drop the legacy export", Context: "Nobody calls it.", Decision: "Remove it.",
		Consequences: "Old scripts break.", Risk: domain.RiskHigh})
	if err != nil || d.Status != domain.DecisionProposed {
		t.Fatalf("propose: %+v %v", d, err)
	}
	return d.ID
}

// ask has agent ask its session's owner a technical question.
func ask(t *testing.T, w *testdb.World, agent testdb.Caller, sessionID uuid.UUID, text string) (questions.AskResult, error) {
	t.Helper()
	return w.Questions.Ask(testdb.Ctx(t), agent.P, sessionID, questions.Input{Text: text, Kind: domain.QuestionTechnical})
}

func count(t *testing.T, w *testdb.World, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := w.Owner.QueryRow(testdb.Ctx(t), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// lease leases up to maxRows deliveries for 30 seconds as bot.
func lease(t *testing.T, w *testdb.World, bot testdb.Caller, maxRows int) []slack.Delivery {
	t.Helper()
	res := w.Do(t, "POST", "/v1/integrations/slack/deliveries/lease", bot.Token,
		map[string]any{"max": maxRows, "lease_seconds": 30})
	wantStatus(t, res, http.StatusOK, "")
	var out struct {
		Deliveries []slack.Delivery `json:"deliveries"`
	}
	res.JSON(t, &out)
	return out.Deliveries
}

func ack(t *testing.T, w *testdb.World, bot testdb.Caller, id uuid.UUID, body map[string]any) testdb.Response {
	t.Helper()
	return w.Do(t, "POST", "/v1/integrations/slack/deliveries/"+id.String()+"/ack", bot.Token, body)
}

func ackResult(t *testing.T, res testdb.Response) slack.AckResult {
	t.Helper()
	wantStatus(t, res, http.StatusOK, "")
	var out slack.AckResult
	res.JSON(t, &out)
	return out
}

// outboxWorld is a world where ben, an engineer, is linked to a Slack user
// and has a session whose agent can ask him questions.
type outboxWorld struct {
	w         *testdb.World
	bot       testdb.Caller
	ben       testdb.Caller
	agent     testdb.Caller
	sessionID uuid.UUID
}

func newOutboxWorld(t *testing.T) outboxWorld {
	t.Helper()
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	o := outboxWorld{w: w, bot: slackBot(t, w), ben: w.User(t, "ben", domain.RoleEngineer)}
	linkSlack(t, w, o.bot, o.ben, "T0ACME:U0BEN")
	s, agent := w.Session(t, o.ben, p.ID)
	o.agent, o.sessionID = agent, s.ID
	return o
}

func (o outboxWorld) ask(t *testing.T, text string) uuid.UUID {
	t.Helper()
	q, err := ask(t, o.w, o.agent, o.sessionID, text)
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	return q.Question.ID
}

// An unlinked Slack user is refused with slack_user_not_linked on every
// route but link redemption, and the decision it tried to approve still
// waits. Only the linked Slack user, in the linked workspace, approves.
func TestUnlinkedSlackUserCannotApprove(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	lena := w.User(t, "lena", domain.RoleLead)
	omar := w.User(t, "omar", domain.RoleLead)
	bot := slackBot(t, w)
	linkSlack(t, w, bot, omar, "T0ACME:U0OMAR")
	d := pendingDecision(t, w, lena, p.ID)
	review := "/v1/decisions/" + d.String() + "/review"
	approve := map[string]any{"verdict": "approved"}

	for _, who := range []string{"T0ACME:U0STRANGER", "T0OTHER:U0OMAR"} {
		for _, r := range []struct {
			method, path string
			body         any
		}{
			{"POST", review, approve},
			{"GET", "/v1/me", nil},
			{"GET", "/v1/projects", nil},
			{"DELETE", "/v1/me/slack-link", nil},
			{"POST", "/v1/integrations/slack/deliveries/lease", map[string]any{"max": 1, "lease_seconds": 30}},
		} {
			res := asSlack(t, w, bot.Token, who, r.method, r.path, r.body)
			if res.Status != http.StatusForbidden || res.ErrorCode() != "slack_user_not_linked" {
				t.Errorf("%s %s as %s: %d %s, want 403 slack_user_not_linked", r.method, r.path, who, res.Status, res.Body)
			}
		}
		// Redeeming a code is the one call an unlinked Slack user makes.
		wantStatus(t, asSlack(t, w, bot.Token, who, "POST", "/v1/integrations/slack/links",
			map[string]any{"code": "ZL-0000-0000-0000"}), http.StatusUnauthorized, "invalid_link_code")
	}

	got := w.Do(t, "GET", "/v1/decisions/"+d.String(), lena.Token, nil)
	wantStatus(t, got, http.StatusOK, "")
	var still decisions.Decision
	got.JSON(t, &still)
	if still.Status != domain.DecisionProposed || still.Review != nil {
		t.Fatalf("decision after refusals = %s", got.Body)
	}
	if n := count(t, w, `SELECT count(*) FROM decision_reviews WHERE decision_id = $1`, d); n != 0 {
		t.Fatalf("%d reviews written", n)
	}
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0OMAR", "POST", review, approve), http.StatusOK, "")
}

// The header is honored only on an integration token with the Slack scope.
// Any other token that sends it is refused as unauthenticated, before any
// lookup, whether or not the Slack user is linked.
func TestSlackHeaderRefusedOnUserToken(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	lena := w.User(t, "lena", domain.RoleLead)
	bot := slackBot(t, w)
	linkSlack(t, w, bot, lena, "T0ACME:U0LENA")
	_, agent := w.Session(t, lena, p.ID)
	sec, _, err := w.Auth.CreateIntegrationToken(testdb.Ctx(t), w.Admin.P, "ci", auth.ScopeChecksRead)
	if err != nil {
		t.Fatal(err)
	}
	ci := w.Caller(t, sec.Value)

	for name, token := range map[string]string{
		"user": lena.Token, "admin": w.Admin.Token, "session": agent.Token, "integration without the scope": ci.Token,
	} {
		for _, r := range []struct{ method, path string }{
			{"GET", "/v1/me"}, {"GET", "/v1/projects"}, {"DELETE", "/v1/me/slack-link"}, {"POST", "/mcp"},
		} {
			res := asSlack(t, w, token, "T0ACME:U0LENA", r.method, r.path, nil)
			if res.Status != http.StatusUnauthorized || res.ErrorCode() != "unauthenticated" {
				t.Errorf("%s %s with a %s token: %d %s, want 401", r.method, r.path, name, res.Status, res.Body)
			}
		}
	}
	// The user token's own link is untouched.
	st := w.Do(t, "GET", "/v1/me/slack-link", lena.Token, nil)
	wantStatus(t, st, http.StatusOK, "")
	if !strings.Contains(string(st.Body), `"linked":true`) {
		t.Fatalf("status = %s", st.Body)
	}

	// The bot itself must name exactly one well-formed Slack user.
	for _, h := range []http.Header{
		{slack.HeaderUser: {"lena"}},
		{slack.HeaderUser: {""}},
		{slack.HeaderUser: {"t0acme:u0lena"}},
		{slack.HeaderUser: {"T0ACME:U0LENA", "T0ACME:U0LENA"}},
	} {
		wantStatus(t, w.DoHeader(t, "GET", "/v1/me", bot.Token, h, nil), http.StatusBadRequest, "invalid_request")
	}
	// With no header, the bot is only itself, and not a person.
	me := w.Do(t, "GET", "/v1/me", bot.Token, nil)
	wantStatus(t, me, http.StatusOK, "")
	if strings.Contains(string(me.Body), `"via"`) {
		t.Fatalf("bot me = %s", me.Body)
	}
	wantStatus(t, w.Do(t, "GET", "/v1/projects", bot.Token, nil), http.StatusForbidden, "forbidden")
}

var linkCodeFormat = regexp.MustCompile(`^ZL-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`)

// A code links once, within its ten minutes, in its own org. Every refusal
// looks the same. The code is shown once and kept nowhere in the clear.
func TestLinkCodeSingleUseAndExpiry(t *testing.T) {
	w := testdb.NewWorld(t)
	ben := w.User(t, "ben", domain.RoleEngineer)
	lena := w.User(t, "lena", domain.RoleLead)
	bot := slackBot(t, w)
	links := "/v1/integrations/slack/links"

	lc := mintCode(t, w, ben)
	if !linkCodeFormat.MatchString(lc.Code) || !lc.ExpiresAt.Equal(w.Clock.Now().Add(slack.CodeTTL)) {
		t.Fatalf("code = %+v", lc)
	}

	// Another org's bot cannot redeem it.
	foreign := w.ForeignAdmin(t)
	fsec, _, err := w.Auth.CreateIntegrationToken(testdb.Ctx(t), foreign.P, "slack", auth.ScopeSlackActAsVerifiedUser)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, asSlack(t, w, fsec.Value, "T0ACME:U0BEN", "POST", links, map[string]any{"code": lc.Code}),
		http.StatusUnauthorized, "invalid_link_code")

	// The code reads as a person types it: lower case, with spaces.
	res := asSlack(t, w, bot.Token, "T0ACME:U0BEN", "POST", links, map[string]any{"code": "  " + strings.ToLower(lc.Code) + " "})
	wantStatus(t, res, http.StatusCreated, "")
	var linked slack.Linked
	res.JSON(t, &linked)
	if linked.User.ID != ben.P.UserID || linked.User.Handle != "ben" || linked.User.Role != domain.RoleEngineer || linked.Replaced {
		t.Fatalf("linked = %s", res.Body)
	}

	// Used once, it is spent, for this Slack user and any other.
	for _, who := range []string{"T0ACME:U0BEN", "T0ACME:U0OTHER"} {
		wantStatus(t, asSlack(t, w, bot.Token, who, "POST", links, map[string]any{"code": lc.Code}),
			http.StatusUnauthorized, "invalid_link_code")
	}

	// A code expires at ten minutes.
	late := mintCode(t, w, lena)
	w.Clock.Advance(slack.CodeTTL)
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0LENA", "POST", links, map[string]any{"code": late.Code}),
		http.StatusUnauthorized, "invalid_link_code")
	// A malformed or missing code gets the same answer.
	for _, body := range []any{map[string]any{"code": "ZL-0000"}, map[string]any{"code": ""}, nil} {
		wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0LENA", "POST", links, body),
			http.StatusUnauthorized, "invalid_link_code")
	}
	// Redemption needs the header.
	wantStatus(t, w.Do(t, "POST", links, bot.Token, map[string]any{"code": late.Code}), http.StatusBadRequest, "invalid_request")

	st := w.Do(t, "GET", "/v1/me/slack-link", ben.Token, nil)
	wantStatus(t, st, http.StatusOK, "")
	var status slack.Status
	st.JSON(t, &status)
	if !status.Linked || status.TeamID != "T0ACME" || status.UserID != "U0BEN" || status.LinkedAt == nil {
		t.Fatalf("status = %s", st.Body)
	}

	// An admin mints a code for someone else. A lead cannot, and a user in
	// another org reads as missing.
	wantStatus(t, w.Do(t, "POST", "/v1/users/"+lena.P.UserID.String()+"/slack-link-code", w.Admin.Token, nil), http.StatusCreated, "")
	wantStatus(t, w.Do(t, "POST", "/v1/users/"+ben.P.UserID.String()+"/slack-link-code", lena.Token, nil), http.StatusForbidden, "forbidden")
	wantStatus(t, w.Do(t, "POST", "/v1/users/"+ben.P.UserID.String()+"/slack-link-code", foreign.Token, nil), http.StatusNotFound, "not_found")

	for _, code := range []string{lc.Code, late.Code} {
		if n := count(t, w, `SELECT count(*) FROM audit_log WHERE detail::text LIKE '%' || $1 || '%'`, code); n != 0 {
			t.Errorf("the audit chain holds a code in %d rows", n)
		}
		if strings.Contains(w.Logs.String(), code) {
			t.Errorf("the logs hold a code")
		}
	}
	if n := count(t, w, `SELECT count(*) FROM audit_log WHERE action = 'slack.link_code.create'`); n != 3 {
		t.Errorf("%d link_code.create rows, want 3", n)
	}
}

// Linking a Zentri user again replaces the old link, and the audit chain
// says what it replaced. A Slack user linked to someone else is refused.
// An admin unlinks anyone, once.
func TestLinkReplacesOldLinkAndAudits(t *testing.T) {
	w := testdb.NewWorld(t)
	ben := w.User(t, "ben", domain.RoleEngineer)
	ann := w.User(t, "ann", domain.RoleEngineer)
	bot := slackBot(t, w)
	links := "/v1/integrations/slack/links"
	linkSlack(t, w, bot, ben, "T0ACME:U0OLD")

	res := asSlack(t, w, bot.Token, "T0ACME:U0NEW", "POST", links, map[string]any{"code": mintCode(t, w, ben).Code})
	wantStatus(t, res, http.StatusCreated, "")
	var linked slack.Linked
	res.JSON(t, &linked)
	if !linked.Replaced || linked.User.Handle != "ben" {
		t.Fatalf("relink = %s", res.Body)
	}
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0OLD", "GET", "/v1/me", nil), http.StatusForbidden, "slack_user_not_linked")
	me := asSlack(t, w, bot.Token, "T0ACME:U0NEW", "GET", "/v1/me", nil)
	wantStatus(t, me, http.StatusOK, "")
	if !strings.Contains(string(me.Body), `"handle":"ben"`) || !strings.Contains(string(me.Body), `"via":"slack"`) {
		t.Fatalf("me = %s", me.Body)
	}

	// U0NEW is ben's. ann's code cannot take it, and stays good for her.
	code := mintCode(t, w, ann).Code
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0NEW", "POST", links, map[string]any{"code": code}),
		http.StatusConflict, "slack_user_linked")
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0ANN", "POST", links, map[string]any{"code": code}), http.StatusCreated, "")

	type row struct {
		kind, actor, detail string
	}
	read := func(action, target string) []row {
		t.Helper()
		rows, err := w.Owner.Query(testdb.Ctx(t), `SELECT actor_kind, coalesce(actor_id::text, ''), detail::text
			FROM audit_log WHERE action = $1 AND target_id = $2 ORDER BY seq`, action, target)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.kind, &r.actor, &r.detail); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	got := read("slack.link", ben.P.UserID.String())
	if len(got) != 2 {
		t.Fatalf("slack.link rows for ben = %+v", got)
	}
	for _, r := range got {
		if r.kind != "integration" || r.actor != bot.P.TokenID.String() {
			t.Errorf("link actor = %s %s, want the bot's token", r.kind, r.actor)
		}
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(got[1].detail), &detail); err != nil {
		t.Fatal(err)
	}
	if detail["replaced"] != true || detail["replaced_slack_user_id"] != "U0OLD" || detail["slack_user_id"] != "U0NEW" {
		t.Errorf("relink detail = %s", got[1].detail)
	}

	path := "/v1/users/" + ben.P.UserID.String() + "/slack-link"
	wantStatus(t, w.Do(t, "DELETE", path, ann.Token, nil), http.StatusForbidden, "forbidden")
	for _, want := range []string{`"unlinked":true`, `"unlinked":false`} {
		res := w.Do(t, "DELETE", path, w.Admin.Token, nil)
		wantStatus(t, res, http.StatusOK, "")
		if !strings.Contains(string(res.Body), want) {
			t.Fatalf("unlink = %s, want %s", res.Body, want)
		}
	}
	unlinks := read("slack.unlink", ben.P.UserID.String())
	if len(unlinks) != 1 || unlinks[0].kind != "admin" {
		t.Fatalf("slack.unlink rows = %+v", unlinks)
	}
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0NEW", "GET", "/v1/me", nil), http.StatusForbidden, "slack_user_not_linked")
}

// A linked lead who registers through Slack gets a queued intent, with no
// session and no token, whatever their role. They cannot start it from
// Slack. The same lead starts it from the CLI.
func TestDelegatedRegisterNeverStartsSession(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	lena := w.User(t, "lena", domain.RoleLead)
	bot := slackBot(t, w)
	linkSlack(t, w, bot, lena, "T0ACME:U0LENA")
	sessionsBefore := count(t, w, `SELECT count(*) FROM sessions`)
	tokensBefore := count(t, w, `SELECT count(*) FROM tokens`)

	res := asSlack(t, w, bot.Token, "T0ACME:U0LENA", "POST", "/v1/projects/"+p.ID.String()+"/intents",
		map[string]any{"prompt": "Add a dark mode toggle to the settings page"})
	wantStatus(t, res, http.StatusCreated, "")
	var out intents.RegisterResult
	res.JSON(t, &out)
	if !out.Registered || out.Intent == nil || out.Intent.Status != domain.IntentQueued || out.Session != nil ||
		out.Token != "" || out.TokenInfo != nil {
		t.Fatalf("register = %s", res.Body)
	}
	if strings.Contains(string(res.Body), `"token"`) || strings.Contains(string(res.Body), "zt_s_") {
		t.Fatalf("register returned a token: %s", res.Body)
	}
	if s, k := count(t, w, `SELECT count(*) FROM sessions`), count(t, w, `SELECT count(*) FROM tokens`); s != sessionsBefore || k != tokensBefore {
		t.Fatalf("sessions %d -> %d, tokens %d -> %d", sessionsBefore, s, tokensBefore, k)
	}
	var actorKind, actor string
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT actor_kind, actor_id::text FROM audit_log
		WHERE target_id = $1 ORDER BY seq LIMIT 1`, out.Intent.ID.String()).Scan(&actorKind, &actor); err != nil {
		t.Fatal(err)
	}
	if actorKind != "user" || actor != lena.P.UserID.String() {
		t.Fatalf("intent audit actor = %s %s, want lena", actorKind, actor)
	}

	start := "/v1/intents/" + out.Intent.ID.String() + "/start"
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0LENA", "POST", start, nil), http.StatusForbidden, "forbidden")
	if s := count(t, w, `SELECT count(*) FROM sessions`); s != sessionsBefore {
		t.Fatalf("a refused start made a session")
	}
	wantStatus(t, w.Do(t, "POST", start, lena.Token, nil), http.StatusCreated, "")
}

// A lead linked to Slack approves a decision through the bot. The audit
// chain names the lead, and the request log names the bot's token and the
// route, never the token itself or the text.
func TestDelegatedLeadApprovesDecision(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	ben := w.User(t, "ben", domain.RoleEngineer)
	lena := w.User(t, "lena", domain.RoleLead)
	bot := slackBot(t, w)
	linkSlack(t, w, bot, lena, "T0ACME:U0LENA")
	linkSlack(t, w, bot, ben, "T0ACME:U0BEN")
	d := pendingDecision(t, w, ben, p.ID)
	review := "/v1/decisions/" + d.String() + "/review"
	comment := "Approved from Slack after a look at callers."

	// The proposer, linked too, is still not a reviewer.
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0BEN", "POST", review, map[string]any{"verdict": "approved"}),
		http.StatusForbidden, "forbidden")

	res := asSlack(t, w, bot.Token, "T0ACME:U0LENA", "POST", review, map[string]any{"verdict": "approved", "comment": comment})
	wantStatus(t, res, http.StatusOK, "")
	var out decisions.Decision
	res.JSON(t, &out)
	if out.Status != domain.DecisionAccepted || out.Review == nil || out.Review.Reviewer.Handle != "lena" {
		t.Fatalf("review = %s", res.Body)
	}
	var actorKind, actor string
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT actor_kind, actor_id::text FROM audit_log
		WHERE action = 'decision.review' AND target_id = $1`, d.String()).Scan(&actorKind, &actor); err != nil {
		t.Fatal(err)
	}
	if actorKind != "user" || actor != lena.P.UserID.String() {
		t.Fatalf("review audit actor = %s %s, want lena", actorKind, actor)
	}

	logs := w.Logs.String()
	var line string
	for l := range strings.SplitSeq(logs, "\n") {
		if strings.Contains(l, `"route":"/v1/decisions/{decision_id}/review"`) && strings.Contains(l, `"status":200`) {
			line = l
		}
	}
	if !strings.Contains(line, `"via":"slack"`) || !strings.Contains(line, `"token_id":"`+bot.P.TokenID.String()+`"`) {
		t.Fatalf("request log = %q", line)
	}
	for _, leak := range []string{bot.Token, comment, "U0LENA"} {
		if strings.Contains(logs, leak) {
			t.Errorf("the logs hold %q", leak)
		}
	}
}

// A linked engineer adds a Slack message to the knowledge base through the
// bot (ADR-0024 F3). The document and its audit row name the engineer, and
// the request log shows the bot. A linked requester and an unlinked Slack
// user are refused, and nobody removes a document through the bot.
func TestSlackUserAddsContext(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	ben := w.User(t, "ben", domain.RoleEngineer)
	rita := w.User(t, "rita", domain.RoleRequester)
	bot := slackBot(t, w)
	linkSlack(t, w, bot, ben, "T0ACME:U0BEN")
	linkSlack(t, w, bot, rita, "T0ACME:U0RITA")
	path := "/v1/projects/" + p.ID.String() + "/context"
	text := "The staging database restarts every Sunday at 02:00 UTC."
	body := map[string]any{"title": "Staging restarts", "body": "Added from Slack by @ben.\n\n" + text}

	res := asSlack(t, w, bot.Token, "T0ACME:U0BEN", "POST", path, body)
	wantStatus(t, res, http.StatusCreated, "")
	var doc kb.Document
	res.JSON(t, &doc)
	if doc.Author.Handle != "ben" || doc.ProjectID != p.ID || doc.Title != "Staging restarts" || doc.Redacted {
		t.Fatalf("added = %s", res.Body)
	}
	var actorKind, actor string
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT actor_kind, actor_id::text FROM audit_log
		WHERE action = 'context.add' AND target_id = $1`, doc.ID.String()).Scan(&actorKind, &actor); err != nil {
		t.Fatal(err)
	}
	if actorKind != "user" || actor != ben.P.UserID.String() {
		t.Fatalf("add audit actor = %s %s, want ben", actorKind, actor)
	}

	w.Clock.Advance(time.Second)
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0RITA", "POST", path, body), http.StatusForbidden, "forbidden")
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0NOBODY", "POST", path, body), http.StatusForbidden, "slack_user_not_linked")
	w.Clock.Advance(time.Second)
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0BEN", "DELETE", path+"/"+doc.ID.String(), nil),
		http.StatusForbidden, "forbidden")
	if n := count(t, w, `SELECT count(*) FROM context_documents WHERE project_id = $1`, p.ID); n != 1 {
		t.Fatalf("documents = %d, want 1", n)
	}

	logs := w.Logs.String()
	var line string
	for l := range strings.SplitSeq(logs, "\n") {
		if strings.Contains(l, `"route":"/v1/projects/{project_id}/context"`) && strings.Contains(l, `"status":201`) {
			line = l
		}
	}
	if !strings.Contains(line, `"via":"slack"`) || !strings.Contains(line, `"token_id":"`+bot.P.TokenID.String()+`"`) {
		t.Fatalf("request log = %q", line)
	}
	for _, leak := range []string{bot.Token, text, "U0BEN"} {
		if strings.Contains(logs, leak) {
			t.Errorf("the logs hold %q", leak)
		}
	}
}

// A delegated principal takes only the allowlisted actions, even as an
// admin. It can unlink itself, after which it is refused.
func TestDelegatedPrincipalTakesOnlyTheAllowlist(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	bot := slackBot(t, w)
	linkSlack(t, w, bot, w.Admin, "T0ACME:U0ADMIN")
	who := "T0ACME:U0ADMIN"

	me := asSlack(t, w, bot.Token, who, "GET", "/v1/me", nil)
	wantStatus(t, me, http.StatusOK, "")
	if !strings.Contains(string(me.Body), `"role":"admin"`) || !strings.Contains(string(me.Body), `"via":"slack"`) {
		t.Fatalf("me = %s", me.Body)
	}
	wantStatus(t, asSlack(t, w, bot.Token, who, "GET", "/v1/projects/"+p.ID.String(), nil), http.StatusOK, "")
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/v1/tokens", nil},
		{"GET", "/v1/users", nil},
		{"POST", "/v1/users", map[string]any{"handle": "eve", "role": "admin"}},
		{"POST", "/v1/integration-tokens", map[string]any{"label": "x", "scope": auth.ScopeChecksRead}},
		{"POST", "/v1/projects", map[string]any{"name": "other"}},
		{"POST", "/v1/projects/" + p.ID.String() + "/sessions", map[string]any{}},
		{"POST", "/v1/me/slack-link-code", nil},
		{"POST", "/v1/integrations/slack/deliveries/lease", map[string]any{"max": 1, "lease_seconds": 30}},
		{"POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"}},
	} {
		w.Clock.Advance(time.Second) // stay inside the Slack user's rate limit
		res := asSlack(t, w, bot.Token, who, r.method, r.path, r.body)
		if res.Status != http.StatusForbidden || res.ErrorCode() != "forbidden" {
			t.Errorf("%s %s delegated: %d %s, want 403 forbidden", r.method, r.path, res.Status, res.Body)
		}
	}
	res := asSlack(t, w, bot.Token, who, "DELETE", "/v1/me/slack-link", nil)
	wantStatus(t, res, http.StatusOK, "")
	if !strings.Contains(string(res.Body), `"unlinked":true`) {
		t.Fatalf("unlink = %s", res.Body)
	}
	wantStatus(t, asSlack(t, w, bot.Token, who, "GET", "/v1/me", nil), http.StatusForbidden, "slack_user_not_linked")
}

// A notice and its Slack delivery commit together. A question whose
// transaction fails at commit, after every write ran, leaves neither. A
// user with no link gets a notice and no delivery.
func TestOutboxEnqueuedInSameTransaction(t *testing.T) {
	o := newOutboxWorld(t)
	w := o.w
	q := o.ask(t, "Should the cache key include the locale?")
	got := lease(t, w, o.bot, 10)
	if len(got) != 1 || got[0].Kind != string(domain.NoticeQuestionAsked) || got[0].TeamID != "T0ACME" ||
		got[0].SlackUserID != "U0BEN" || got[0].Text == "" || !strings.Contains(string(got[0].Payload), q.String()) {
		t.Fatalf("deliveries = %+v", got)
	}
	var noticeText string
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT payload->>'question_id' FROM notices
		WHERE user_id = $1 AND kind = 'question_asked'`, o.ben.P.UserID).Scan(&noticeText); err != nil || noticeText != q.String() {
		t.Fatalf("notice for the delivery: %q %v", noticeText, err)
	}

	// ann has no link.
	ann := w.User(t, "ann", domain.RoleEngineer)
	s, agent := w.Session(t, ann, w.Project(t, "api").ID)
	if _, err := ask(t, w, agent, s.ID, "Which region should the bucket live in?"); err != nil {
		t.Fatal(err)
	}
	if n := count(t, w, `SELECT count(*) FROM slack_deliveries`); n != 1 {
		t.Fatalf("%d deliveries, want 1", n)
	}

	ctx := testdb.Ctx(t)
	for _, sql := range []string{
		`CREATE FUNCTION fail_at_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		 BEGIN RAISE EXCEPTION 'this test fails the commit'; END $$`,
		`CREATE CONSTRAINT TRIGGER fail_at_commit AFTER INSERT ON questions
		 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_at_commit()`,
	} {
		if _, err := w.Owner.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	before := map[string]int{}
	tables := []string{"questions", "notices", "slack_deliveries"}
	for _, tbl := range tables {
		before[tbl] = count(t, w, `SELECT count(*) FROM `+tbl)
	}
	if _, err := ask(t, w, o.agent, o.sessionID, "Should the retry budget be per tenant?"); err == nil {
		t.Fatal("the ask committed past the failing trigger")
	}
	for _, tbl := range tables {
		if n := count(t, w, `SELECT count(*) FROM `+tbl); n != before[tbl] {
			t.Errorf("%s: %d rows after a rolled-back ask, want %d", tbl, n, before[tbl])
		}
	}
}

// A lease that runs out without an ack makes the row due again, with a new
// lease ID and one more attempt. Bad lease sizes are refused.
func TestOutboxLeaseExpiryRedelivers(t *testing.T) {
	o := newOutboxWorld(t)
	w := o.w
	o.ask(t, "Should the cache key include the locale?")

	first := lease(t, w, o.bot, 10)
	if len(first) != 1 || first[0].Attempt != 1 || first[0].LeaseID == uuid.Nil {
		t.Fatalf("first lease = %+v", first)
	}
	if again := lease(t, w, o.bot, 10); len(again) != 0 {
		t.Fatalf("a held row leased twice: %+v", again)
	}
	w.Clock.Advance(29 * time.Second)
	if again := lease(t, w, o.bot, 10); len(again) != 0 {
		t.Fatalf("leased before the lease ran out: %+v", again)
	}
	w.Clock.Advance(time.Second)
	second := lease(t, w, o.bot, 10)
	if len(second) != 1 || second[0].ID != first[0].ID || second[0].Attempt != 2 || second[0].LeaseID == first[0].LeaseID {
		t.Fatalf("second lease = %+v, first %+v", second, first)
	}
	if second[0].Text != first[0].Text || string(second[0].Payload) != string(first[0].Payload) {
		t.Fatalf("the redelivery changed: %+v", second[0])
	}

	path := "/v1/integrations/slack/deliveries/lease"
	for _, body := range []map[string]any{
		{"max": 0, "lease_seconds": 30}, {"max": slack.MaxLease + 1, "lease_seconds": 30},
		{"max": 1, "lease_seconds": slack.MinLeaseSeconds - 1}, {"max": 1, "lease_seconds": slack.MaxLeaseSeconds + 1},
		{"max": 1}, {"max": 1, "lease_seconds": 30, "extra": true},
	} {
		wantStatus(t, w.Do(t, "POST", path, o.bot.Token, body), http.StatusBadRequest, "invalid_request")
	}
}

// retry backs off from the base, doubling, and a longer Retry-After wins.
// The eighth attempt is the last. failed closes a row at once, and a lease
// that runs out on the last attempt makes the row dead.
func TestOutboxRetryBackoffAndDead(t *testing.T) {
	o := newOutboxWorld(t)
	w := o.w
	o.ask(t, "Should the cache key include the locale?")

	for attempt := 1; attempt <= slack.MaxAttempts; attempt++ {
		got := lease(t, w, o.bot, 1)
		if len(got) != 1 || got[0].Attempt != attempt {
			t.Fatalf("attempt %d: lease = %+v", attempt, got)
		}
		body := map[string]any{"lease_id": got[0].LeaseID, "outcome": "retry", "error_type": "slack_unavailable"}
		want := slack.DefaultRetryBase << (attempt - 1)
		if attempt == 1 {
			body["retry_after_seconds"] = 45
			want = 45 * time.Second
		}
		res := ackResult(t, ack(t, w, o.bot, got[0].ID, body))
		if attempt == slack.MaxAttempts {
			if res.Status != domain.DeliveryDead || res.NextAttemptAt != nil {
				t.Fatalf("last attempt: ack = %+v", res)
			}
			break
		}
		if res.Status != domain.DeliveryPending || res.NextAttemptAt == nil || !res.NextAttemptAt.Equal(w.Clock.Now().Add(want)) {
			t.Fatalf("attempt %d: ack = %+v, want next in %v", attempt, res, want)
		}
		// The same ack again changes nothing.
		if again := ackResult(t, ack(t, w, o.bot, got[0].ID, body)); !again.NextAttemptAt.Equal(*res.NextAttemptAt) {
			t.Fatalf("attempt %d: a repeated retry moved the row: %+v", attempt, again)
		}
		w.Clock.Advance(want - time.Second)
		if early := lease(t, w, o.bot, 1); len(early) != 0 {
			t.Fatalf("attempt %d: leased before its backoff: %+v", attempt, early)
		}
		w.Clock.Advance(time.Second)
	}
	w.Clock.Advance(time.Hour)
	if left := lease(t, w, o.bot, 10); len(left) != 0 {
		t.Fatalf("a dead row leased: %+v", left)
	}
	if n := count(t, w, `SELECT count(*) FROM slack_deliveries WHERE status = 'dead' AND last_error_type = 'slack_unavailable'`); n != 1 {
		t.Fatalf("%d dead rows with the error type", n)
	}

	o.ask(t, "Should the retry budget be per tenant?")
	got := lease(t, w, o.bot, 1)
	res := ackResult(t, ack(t, w, o.bot, got[0].ID, map[string]any{
		"lease_id": got[0].LeaseID, "outcome": "failed", "error_type": "slack_rejected"}))
	if res.Status != domain.DeliveryDead {
		t.Fatalf("failed ack = %+v", res)
	}

	o.ask(t, "Should old exports be kept for a year?")
	var id uuid.UUID
	for attempt := 1; attempt <= slack.MaxAttempts; attempt++ {
		got := lease(t, w, o.bot, 1)
		if len(got) != 1 || got[0].Attempt != attempt {
			t.Fatalf("expiring attempt %d: lease = %+v", attempt, got)
		}
		id = got[0].ID
		w.Clock.Advance(30 * time.Second)
	}
	if left := lease(t, w, o.bot, 10); len(left) != 0 {
		t.Fatalf("a row past its last lease leased: %+v", left)
	}
	if n := count(t, w, `SELECT count(*) FROM slack_deliveries WHERE id = $1 AND status = 'dead'`, id); n != 1 {
		t.Fatal("the row whose last lease ran out is not dead")
	}

	m := w.Do(t, "GET", "/metrics", w.Admin.Token, nil)
	wantStatus(t, m, http.StatusOK, "")
	if !strings.Contains(string(m.Body), `zentri_slack_deliveries_total{outcome="dead"} 3`) ||
		!strings.Contains(string(m.Body), fmt.Sprintf(`zentri_slack_deliveries_total{outcome="retried"} %d`, slack.MaxAttempts-1)) {
		t.Fatalf("metrics:\n%s", grepLines(string(m.Body), "zentri_slack_deliveries_total"))
	}
}

func grepLines(s, sub string) string {
	var out []string
	for l := range strings.SplitSeq(s, "\n") {
		if strings.Contains(l, sub) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// Only the current lease closes a row. A stale lease is refused with 409
// and changes nothing. Once a row is closed, any ack returns its state.
func TestOutboxAckWithStaleLeaseRefused(t *testing.T) {
	o := newOutboxWorld(t)
	w := o.w
	o.ask(t, "Should the cache key include the locale?")

	first := lease(t, w, o.bot, 1)[0]
	w.Clock.Advance(30 * time.Second)
	second := lease(t, w, o.bot, 1)[0]
	if second.ID != first.ID || second.LeaseID == first.LeaseID {
		t.Fatalf("leases = %+v, %+v", first, second)
	}

	for _, stale := range []uuid.UUID{first.LeaseID, uuid.New()} {
		wantStatus(t, ack(t, w, o.bot, first.ID, map[string]any{"lease_id": stale, "outcome": "delivered"}),
			http.StatusConflict, "lease_lost")
	}
	var status string
	var leaseID uuid.UUID
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT status, lease_id FROM slack_deliveries WHERE id = $1`, first.ID).
		Scan(&status, &leaseID); err != nil {
		t.Fatal(err)
	}
	if status != "pending" || leaseID != second.LeaseID {
		t.Fatalf("after stale acks: %s %s", status, leaseID)
	}

	for _, body := range []map[string]any{
		{"outcome": "delivered"},
		{"lease_id": second.LeaseID, "outcome": "posted"},
		{"lease_id": second.LeaseID, "outcome": "retry", "error_type": "slack_on_fire"},
		{"lease_id": second.LeaseID, "outcome": "retry", "retry_after_seconds": -1},
	} {
		wantStatus(t, ack(t, w, o.bot, first.ID, body), http.StatusBadRequest, "invalid_request")
	}
	wantStatus(t, ack(t, w, o.bot, uuid.New(), map[string]any{"lease_id": second.LeaseID, "outcome": "delivered"}),
		http.StatusNotFound, "not_found")

	if res := ackResult(t, ack(t, w, o.bot, first.ID, map[string]any{"lease_id": second.LeaseID, "outcome": "delivered"})); res.Status != domain.DeliveryDelivered {
		t.Fatalf("ack = %+v", res)
	}
	for _, l := range []uuid.UUID{second.LeaseID, first.LeaseID} {
		if res := ackResult(t, ack(t, w, o.bot, first.ID, map[string]any{"lease_id": l, "outcome": "retry"})); res.Status != domain.DeliveryDelivered {
			t.Fatalf("ack of a delivered row = %+v", res)
		}
	}
	if n := count(t, w, `SELECT count(*) FROM slack_deliveries WHERE id = $1 AND status = 'delivered' AND delivered_at IS NOT NULL`, first.ID); n != 1 {
		t.Fatal("the row is not delivered")
	}
}

// Another org's bot sees none of this org's deliveries, and a delivery
// here reads as missing to it.
func TestOutboxStaysInItsOrg(t *testing.T) {
	o := newOutboxWorld(t)
	w := o.w
	o.ask(t, "Should the cache key include the locale?")
	foreign := w.ForeignAdmin(t)
	sec, _, err := w.Auth.CreateIntegrationToken(testdb.Ctx(t), foreign.P, "slack", auth.ScopeSlackActAsVerifiedUser)
	if err != nil {
		t.Fatal(err)
	}
	theirs := w.Caller(t, sec.Value)
	if got := lease(t, w, theirs, 10); len(got) != 0 {
		t.Fatalf("another org's bot leased %+v", got)
	}
	ours := lease(t, w, o.bot, 10)
	wantStatus(t, ack(t, w, theirs, ours[0].ID, map[string]any{"lease_id": ours[0].LeaseID, "outcome": "delivered"}),
		http.StatusNotFound, "not_found")
	if res := ackResult(t, ack(t, w, o.bot, ours[0].ID, map[string]any{"lease_id": ours[0].LeaseID, "outcome": "delivered"})); res.Status != domain.DeliveryDelivered {
		t.Fatalf("ack = %+v", res)
	}
}

// Unlinking ends the user's pending deliveries, so the Slack user who is
// no longer linked gets nothing more. Later notices write no delivery.
func TestUnlinkDropsPendingDeliveries(t *testing.T) {
	o := newOutboxWorld(t)
	w := o.w
	o.ask(t, "Should the cache key include the locale?")

	res := asSlack(t, w, o.bot.Token, "T0ACME:U0BEN", "DELETE", "/v1/me/slack-link", nil)
	wantStatus(t, res, http.StatusOK, "")
	if !strings.Contains(string(res.Body), `"unlinked":true`) {
		t.Fatalf("unlink = %s", res.Body)
	}
	if got := lease(t, w, o.bot, 10); len(got) != 0 {
		t.Fatalf("leased after the unlink: %+v", got)
	}
	o.ask(t, "Should the retry budget be per tenant?")
	if n := count(t, w, `SELECT count(*) FROM slack_deliveries WHERE status = 'pending'`); n != 0 {
		t.Fatalf("%d pending deliveries after the unlink", n)
	}
	var actorKind, actor, dropped string
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT actor_kind, actor_id::text, detail->>'dropped_deliveries'
		FROM audit_log WHERE action = 'slack.unlink'`).Scan(&actorKind, &actor, &dropped); err != nil {
		t.Fatal(err)
	}
	if actorKind != "user" || actor != o.ben.P.UserID.String() || dropped != "1" {
		t.Fatalf("unlink audit = %s %s dropped %s", actorKind, actor, dropped)
	}
}

// The prune deletes deliveries created more than 30 days ago by the
// database clock, whatever their status, and keeps younger ones. It counts
// what it deleted.
func TestPruneDeletesDeliveriesOlderThan30Days(t *testing.T) {
	o := newOutboxWorld(t)
	w := o.w
	ctx := testdb.Ctx(t)
	pending, dead, young := o.ask(t, "Should the cache key include the locale?"),
		o.ask(t, "Should the retry budget be per tenant?"), o.ask(t, "Which region should the bucket live in?")
	for _, row := range []struct {
		question uuid.UUID
		days     int
		status   string
	}{{pending, 31, "pending"}, {dead, 45, "dead"}, {young, 29, "pending"}} {
		if _, err := w.Owner.Exec(ctx, `UPDATE slack_deliveries SET created_at = now() - make_interval(days => $2), status = $3
			WHERE payload->>'question_id' = $1`, row.question.String(), row.days, row.status); err != nil {
			t.Fatal(err)
		}
	}

	n, err := w.Slack.Prune(ctx)
	if err != nil || n != 2 {
		t.Fatalf("prune = %d %v, want 2", n, err)
	}
	var left []string
	rows, err := w.Owner.Query(ctx, `SELECT payload->>'question_id' FROM slack_deliveries`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	if rows.Err() != nil || len(left) != 1 || left[0] != young.String() {
		t.Fatalf("left after the prune = %v %v, want only the 29-day-old row", left, rows.Err())
	}
	if n, err := w.Slack.Prune(ctx); err != nil || n != 0 {
		t.Fatalf("second prune = %d %v, want 0", n, err)
	}
	rec := httptest.NewRecorder()
	w.Metrics.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "zentri_slack_deliveries_pruned_total 2\n") {
		t.Fatalf("metrics lack the pruned count: %s", grepLines(rec.Body.String(), "pruned"))
	}
}

// The app role still cannot delete from the outbox, and is not a member of
// the role that can. It, and not PUBLIC, may run the prune, which runs as
// zentri_retention with a pinned search_path. zentri_retention can do
// nothing else. A second database in the cluster migrates past the role the
// first one made.
func TestPruneRoleIsScoped(t *testing.T) {
	o := newOutboxWorld(t)
	w := o.w
	ctx := testdb.Ctx(t)
	o.ask(t, "Should the cache key include the locale?")

	_, err := w.App.Exec(ctx, `DELETE FROM slack_deliveries`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("DELETE as zentri_app: %v, want permission denied", err)
	}
	if n := count(t, w, `SELECT count(*) FROM slack_deliveries`); n != 1 {
		t.Fatalf("%d deliveries after a refused DELETE, want 1", n)
	}

	var appDeletes, appIsRetention, publicRuns, appRuns, definer, retentionLogs, retentionExtra bool
	var owner string
	var config []string
	if err := w.Owner.QueryRow(ctx, `SELECT
		has_table_privilege('zentri_app', 'slack_deliveries', 'DELETE'),
		pg_has_role('zentri_app', 'zentri_retention', 'MEMBER'),
		has_function_privilege('public', 'prune_slack_deliveries()', 'EXECUTE'),
		has_function_privilege('zentri_app', 'prune_slack_deliveries()', 'EXECUTE'),
		p.prosecdef, pg_get_userbyid(p.proowner), p.proconfig,
		(SELECT rolcanlogin FROM pg_roles WHERE rolname = 'zentri_retention'),
		has_table_privilege('zentri_retention', 'slack_deliveries', 'INSERT, UPDATE, TRUNCATE')
			OR has_column_privilege('zentri_retention', 'slack_deliveries', 'text', 'SELECT')
			OR has_table_privilege('zentri_retention', 'notices', 'SELECT, DELETE')
		FROM pg_proc p WHERE p.proname = 'prune_slack_deliveries'`).Scan(
		&appDeletes, &appIsRetention, &publicRuns, &appRuns, &definer, &owner, &config, &retentionLogs, &retentionExtra); err != nil {
		t.Fatal(err)
	}
	if appDeletes || appIsRetention || publicRuns || !appRuns {
		t.Errorf("zentri_app deletes %v, is zentri_retention %v; PUBLIC runs the prune %v, zentri_app %v",
			appDeletes, appIsRetention, publicRuns, appRuns)
	}
	if !definer || owner != "zentri_retention" || len(config) != 1 || config[0] != "search_path=pg_catalog, pg_temp" {
		t.Errorf("prune function: security definer %v, owner %s, config %v", definer, owner, config)
	}
	if retentionLogs || retentionExtra {
		t.Errorf("zentri_retention can log in %v, or holds more than the prune needs %v", retentionLogs, retentionExtra)
	}

	second := testdb.New(t)
	var roles int
	if err := second.Owner.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname = 'zentri_retention'`).Scan(&roles); err != nil || roles != 1 {
		t.Fatalf("zentri_retention roles after a second migration = %d %v", roles, err)
	}
}

// Every user notice reaches a linked recipient's outbox in the transaction
// that writes it, not only the notices a batch carries. A watcher tells the
// matched intent's owner, an escalation tells each lead, and the end of an
// intent tells the owner of the intent queued behind it. A recipient with no
// link gets the notice and no delivery, and a rolled-back escalation leaves
// neither.
func TestIntentNoticesReachTheOutbox(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	proj := w.Project(t, "core")
	bot := slackBot(t, w)
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	carol := w.User(t, "carol", domain.RoleEngineer)
	lee := w.User(t, "lee", domain.RoleLead)
	lou := w.User(t, "lou", domain.RoleLead)
	linkSlack(t, w, bot, alice, "T0ACME:U0ALICE")
	linkSlack(t, w, bot, lee, "T0ACME:U0LEE")

	register := func(c testdb.Caller, prompt string, in intents.RegisterInput) (intents.RegisterResult, error) {
		t.Helper()
		w.Clock.Advance(6 * time.Second)
		in.Input = intents.Input{Prompt: prompt}
		return w.Intents.Register(ctx, c.P, proj, in)
	}
	const prompt = "LED-40 add pagination to the audit log API in server/internal/api/audit.go"
	first, err := register(alice, prompt, intents.RegisterInput{})
	if err != nil || first.Session == nil {
		t.Fatalf("first = %+v %v", first, err)
	}
	watch, err := register(bob, prompt, intents.RegisterInput{AcceptDefault: true})
	if err != nil || *watch.Intent.Resolution != domain.ResolutionJoinAsWatcher || *watch.Intent.MatchedIntentID != first.Intent.ID {
		t.Fatalf("watcher = %+v %v", watch, err)
	}
	esc, err := register(carol, prompt, intents.RegisterInput{Resolution: domain.ResolutionEscalate})
	if err != nil || esc.Intent.Status != domain.IntentEscalated {
		t.Fatalf("escalation = %+v %v", esc, err)
	}
	queued, err := register(alice, prompt, intents.RegisterInput{Resolution: domain.ResolutionQueue})
	if err != nil || queued.Intent.Status != domain.IntentQueued || *queued.Intent.MatchedIntentID != first.Intent.ID {
		t.Fatalf("queued = %+v %v", queued, err)
	}
	for _, to := range []domain.SessionStatus{domain.SessionRunning, domain.SessionDone} {
		if _, err := w.Sessions.Transition(ctx, alice.P.Actor(), first.Session.ID, to); err != nil {
			t.Fatalf("session to %s: %v", to, err)
		}
	}

	type sent struct{ user, kind, intent string }
	var got []sent
	for _, d := range lease(t, w, bot, 50) {
		var p struct {
			IntentID string `json:"intent_id"`
		}
		if err := json.Unmarshal(d.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if d.TeamID != "T0ACME" || d.Text == "" {
			t.Errorf("delivery %s: team %q, text %q", d.Kind, d.TeamID, d.Text)
		}
		got = append(got, sent{d.SlackUserID, d.Kind, p.IntentID})
	}
	want := []sent{
		{"U0ALICE", string(domain.NoticeIntentWatcher), watch.Intent.ID.String()},
		{"U0LEE", string(domain.NoticeIntentEscalated), esc.Intent.ID.String()},
		{"U0ALICE", string(domain.NoticeIntentUnblocked), queued.Intent.ID.String()},
	}
	slices.SortFunc(got, func(a, b sent) int { return strings.Compare(a.kind, b.kind) })
	slices.SortFunc(want, func(a, b sent) int { return strings.Compare(a.kind, b.kind) })
	if !slices.Equal(got, want) {
		t.Fatalf("deliveries = %v, want %v", got, want)
	}
	if n := count(t, w, `SELECT count(*) FROM notices WHERE user_id = $1 AND kind = 'intent_escalated'`, lou.P.UserID); n != 1 {
		t.Fatalf("lou has %d escalation notices, want 1 with no delivery", n)
	}

	for _, sql := range []string{
		`CREATE FUNCTION fail_at_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		 BEGIN RAISE EXCEPTION 'this test fails the commit'; END $$`,
		`CREATE CONSTRAINT TRIGGER fail_at_commit AFTER INSERT ON intents
		 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_at_commit()`,
	} {
		if _, err := w.Owner.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	notices, deliveries := count(t, w, `SELECT count(*) FROM notices`), count(t, w, `SELECT count(*) FROM slack_deliveries`)
	if _, err := register(carol, prompt, intents.RegisterInput{Resolution: domain.ResolutionEscalate}); err == nil {
		t.Fatal("the escalation committed past the failing trigger")
	}
	if n, d := count(t, w, `SELECT count(*) FROM notices`), count(t, w, `SELECT count(*) FROM slack_deliveries`); n != notices || d != deliveries {
		t.Fatalf("a rolled-back escalation left notices %d -> %d, deliveries %d -> %d", notices, n, deliveries, d)
	}
}

// Each Slack user the bot acts for has a bucket of its own, inside the bot
// token's: past its burst a delegated call gets 429 with Retry-After, and
// another Slack user is not slowed. Link-code guesses made as one Slack user
// spend the same bucket. Each refusal is counted as slack_user.
func TestSlackUserRateLimit(t *testing.T) {
	w := testdb.NewWorld(t)
	bot := slackBot(t, w)
	ana := w.User(t, "ana", domain.RoleEngineer)
	bo := w.User(t, "bo", domain.RoleEngineer)
	linkSlack(t, w, bot, ana, "T0ACME:U0ANA")
	linkSlack(t, w, bot, bo, "T0ACME:U0BO")

	for i := 0; i < ratelimit.SlackUser.Burst-1; i++ {
		wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0ANA", "GET", "/v1/me", nil), http.StatusOK, "")
	}
	res := asSlack(t, w, bot.Token, "T0ACME:U0ANA", "GET", "/v1/me", nil)
	wantStatus(t, res, http.StatusTooManyRequests, "rate_limited")
	if secs, err := strconv.Atoi(res.Header.Get("Retry-After")); err != nil || secs < 1 {
		t.Fatalf("Retry-After = %q", res.Header.Get("Retry-After"))
	}
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0BO", "GET", "/v1/me", nil), http.StatusOK, "")
	wantStatus(t, asSlack(t, w, bot.Token, "T0OTHER:U0ANA", "GET", "/v1/me", nil), http.StatusForbidden, "slack_user_not_linked")

	guess := map[string]any{"code": "ZL-0000-0000-0000"}
	for i := 0; i < ratelimit.SlackUser.Burst; i++ {
		wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0EVE", "POST", "/v1/integrations/slack/links", guess),
			http.StatusUnauthorized, "invalid_link_code")
	}
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0EVE", "POST", "/v1/integrations/slack/links", guess),
		http.StatusTooManyRequests, "rate_limited")

	w.Clock.Advance(time.Second)
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0ANA", "GET", "/v1/me", nil), http.StatusOK, "")
	rec := httptest.NewRecorder()
	w.Metrics.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `zentri_rate_limited_total{limiter="slack_user"} 2`+"\n") {
		t.Fatalf("metrics lack the slack_user refusals: %s", grepLines(rec.Body.String(), "rate_limited"))
	}
}

// A request a linked Slack user leaves in a project a runner serves tells
// every lead but the requester, in Slack too, so they can dispatch it. A
// lead dispatches it through the bot; the requester cannot.
func TestSlackQueuedRequestOffersDispatch(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	lena := w.User(t, "lena", domain.RoleLead)
	leo := w.User(t, "leo", domain.RoleLead)
	w.User(t, "ben", domain.RoleEngineer)
	rita := w.User(t, "rita", domain.RoleRequester)
	bot := slackBot(t, w)
	linkSlack(t, w, bot, lena, "T0ACME:U0LENA")
	linkSlack(t, w, bot, rita, "T0ACME:U0RITA")
	intentsPath := "/v1/projects/" + p.ID.String() + "/intents"
	register := func(who, prompt string) intents.Intent {
		t.Helper()
		res := asSlack(t, w, bot.Token, who, "POST", intentsPath, map[string]any{"prompt": prompt})
		wantStatus(t, res, http.StatusCreated, "")
		var out intents.RegisterResult
		res.JSON(t, &out)
		if !out.Registered || out.Intent.Status != domain.IntentQueued {
			t.Fatalf("register = %s", res.Body)
		}
		return *out.Intent
	}
	queuedTo := func(id uuid.UUID) map[uuid.UUID]int {
		t.Helper()
		rows, err := w.Owner.Query(testdb.Ctx(t), `SELECT user_id FROM notices
			WHERE kind = 'intent_queued' AND payload->>'intent_id' = $1`, id.String())
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[uuid.UUID]int{}
		for rows.Next() {
			var u uuid.UUID
			if err := rows.Scan(&u); err != nil {
				t.Fatal(err)
			}
			out[u]++
		}
		return out
	}

	// No runner serves the project: nobody is told.
	before := register("T0ACME:U0RITA", "Add a dark mode toggle to the settings page")
	if got := queuedTo(before.ID); len(got) != 0 {
		t.Fatalf("intent_queued with no runner: %v", got)
	}

	if _, err := w.Runners.Register(testdb.Ctx(t), w.Admin.P, runners.RegisterInput{Name: "build-1",
		Agents: []domain.AgentKind{domain.AgentClaude}, ProjectIDs: []uuid.UUID{p.ID}, Providers: []string{"team"}}); err != nil {
		t.Fatal(err)
	}
	asked := register("T0ACME:U0RITA", "Translate the onboarding emails into Portuguese")
	got := queuedTo(asked.ID)
	if len(got) != 2 || got[lena.P.UserID] != 1 || got[leo.P.UserID] != 1 {
		t.Fatalf("intent_queued went to %v, want lena and leo once", got)
	}
	var payload map[string]any
	var text string
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT payload, text FROM slack_deliveries
		WHERE kind = 'intent_queued' AND user_id = $1`, lena.P.UserID).Scan(&payload, &text); err != nil {
		t.Fatalf("lena's delivery: %v", err)
	}
	if payload["intent_id"] != asked.ID.String() || payload["project_id"] != p.ID.String() || payload["by"] != "rita" {
		t.Fatalf("delivery payload = %v", payload)
	}
	if !strings.Contains(text, "zt dispatch "+asked.ID.String()) {
		t.Fatalf("delivery text = %q", text)
	}
	if n := count(t, w, `SELECT count(*) FROM slack_deliveries WHERE kind = 'intent_queued'`); n != 1 {
		t.Fatalf("%d intent_queued deliveries, want only lena's (leo has no link)", n)
	}

	// A lead's own Slack request tells the other leads, not the lead.
	own := register("T0ACME:U0LENA", "Speed up the nightly invoice PDF renderer")
	if got := queuedTo(own.ID); len(got) != 1 || got[leo.P.UserID] != 1 {
		t.Fatalf("lena's own request told %v, want leo only", got)
	}
	// Work queued from the CLI tells nobody.
	cli := w.Do(t, "POST", intentsPath, rita.Token, map[string]any{"prompt": "Document the GraphQL pagination cursors for partners"})
	wantStatus(t, cli, http.StatusCreated, "")
	var direct intents.RegisterResult
	cli.JSON(t, &direct)
	if got := queuedTo(direct.Intent.ID); len(got) != 0 {
		t.Fatalf("a CLI request told %v", got)
	}

	dispatch := "/v1/intents/" + asked.ID.String() + "/dispatch"
	body := map[string]any{"agent": "claude"}
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0RITA", "POST", dispatch, body), http.StatusForbidden, "forbidden")
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0NOBODY", "POST", dispatch, body), http.StatusForbidden, "slack_user_not_linked")
	// No provider yet: the rule passed and the dispatch says why it cannot run.
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0LENA", "POST", dispatch, body), http.StatusConflict, "no_provider")
	svc := fmt.Sprintf(`{"service_provider":{"providers":{"claude":"team"},"daily_cap":5,"expires_at":%q}}`,
		testdb.Start.Add(30*24*time.Hour).Format(time.RFC3339))
	wantStatus(t, w.Do(t, "PATCH", "/v1/projects/"+p.ID.String()+"/dispatch", lena.Token, json.RawMessage(svc)), http.StatusOK, "")
	res := asSlack(t, w, bot.Token, "T0ACME:U0LENA", "POST", dispatch, body)
	wantStatus(t, res, http.StatusOK, "")
	var d runners.Dispatched
	res.JSON(t, &d)
	if d.IntentID != asked.ID || d.Dispatch != domain.DispatchApproved {
		t.Fatalf("dispatch = %s", res.Body)
	}
	wantStatus(t, asSlack(t, w, bot.Token, "T0ACME:U0LENA", "POST", dispatch, body), http.StatusConflict, "already_dispatched")
}
