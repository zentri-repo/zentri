// SPDX-License-Identifier: Apache-2.0

//go:build integration

package router_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/router"
	"zentri.dev/zentri/server/internal/stats"
	"zentri.dev/zentri/server/internal/testdb"
)

var claude = router.Models{Cheap: "claude-haiku-4-5", Frontier: "claude-opus-4-1"}

func start(t *testing.T, w *testdb.World, who testdb.Caller, p projects.Project, prompt string, req *router.Request) intents.RegisterResult {
	t.Helper()
	r, err := w.Intents.Register(testdb.Ctx(t), who.P, p, intents.RegisterInput{
		Input: intents.Input{Prompt: prompt}, Resolution: domain.ResolutionRunAnyway, Route: req,
	})
	if err != nil || r.Session == nil {
		t.Fatalf("register %q: %v %+v", prompt, err, r)
	}
	return r
}

// stored is a session_routes row with NULLs as empty strings.
func stored(t *testing.T, w *testdb.World, sessionID uuid.UUID) (router.Route, bool) {
	t.Helper()
	var r router.Route
	var tier, model, rule, classifier, skipped *string
	err := w.Owner.QueryRow(testdb.Ctx(t), `
		SELECT agent, auth, tier, model, rule, classifier, skipped FROM session_routes WHERE session_id = $1`, sessionID).
		Scan(&r.Agent, &r.Auth, &tier, &model, &rule, &classifier, &skipped)
	if err == pgx.ErrNoRows {
		return router.Route{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	r.Tier, r.Model, r.Rule = domain.RouteTier(str(tier)), str(model), domain.RouteRule(str(rule))
	r.Classifier, r.Skipped = domain.RouteClassifier(str(classifier)), domain.RouteSkip(str(skipped))
	return r, true
}

func TestRoutesRecordedAndCounted(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	p, off := w.Project(t, "web"), w.Project(t, "api")
	ben := w.User(t, "ben", domain.RoleEngineer)
	lena := w.User(t, "lena", domain.RoleLead)
	v, err := w.Router.SetConfig(ctx, lena.P, p.ID, router.Config{
		Enabled: true, Models: map[domain.AgentKind]router.Models{domain.AgentClaude: claude}, CheapTerms: []string{"Tweak"},
	})
	if err != nil || !v.Enabled || v.UpdatedAt == nil || v.CheapTerms[0] != "tweak" {
		t.Fatalf("SetConfig = %+v, %v", v, err)
	}
	if got, err := w.Router.Config(ctx, p.ID); err != nil || !got.Enabled || got.Models[domain.AgentClaude] != claude {
		t.Fatalf("Config = %+v, %v", got, err)
	}

	apiKey := &router.Request{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey}
	cases := []struct {
		name    string
		project projects.Project
		prompt  string
		req     *router.Request
		want    *router.Route
		stored  bool
	}{
		{"cheap", p, "Fix the typo in README.md", apiKey, &router.Route{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey,
			Tier: domain.TierCheap, Model: claude.Cheap, Rule: domain.RuleCheapTerm, Classifier: domain.ClassifierRules}, true},
		{"frontier", p, "Redesign the session token refresh to remove the race between concurrent refreshes", apiKey,
			&router.Route{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey, Tier: domain.TierFrontier, Model: claude.Frontier,
				Rule: domain.RuleFrontierTerm, Classifier: domain.ClassifierRules}, true},
		{"project term", p, "Tweak the onboarding copy so it reads better for new users of the app", apiKey,
			&router.Route{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey, Tier: domain.TierCheap, Model: claude.Cheap,
				Rule: domain.RuleCheapTerm, Classifier: domain.ClassifierRules}, true},
		{"subscription by default", p, "Bump the lint version", &router.Request{Agent: domain.AgentClaude},
			&router.Route{Agent: domain.AgentClaude, Auth: domain.AuthSubscription, Tier: domain.TierCheap,
				Rule: domain.RuleCheapTerm, Classifier: domain.ClassifierRules, Skipped: domain.SkipSubscription}, true},
		{"no model for the agent", p, "Rename the settings tab", &router.Request{Agent: domain.AgentCodex, Auth: domain.AuthAPIKey},
			&router.Route{Agent: domain.AgentCodex, Auth: domain.AuthAPIKey, Tier: domain.TierCheap,
				Rule: domain.RuleCheapTerm, Classifier: domain.ClassifierRules, Skipped: domain.SkipNoModel}, true},
		{"router off", off, "Fix the typo in CONTRIBUTING.md", apiKey,
			&router.Route{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey, Skipped: domain.SkipDisabled}, false},
		{"no route asked for", p, "Fix the typo in SECURITY.md", nil, nil, false},
	}
	for _, c := range cases {
		r := start(t, w, ben, c.project, c.prompt, c.req)
		switch {
		case (r.Route == nil) != (c.want == nil):
			t.Errorf("%s: route = %+v, want %+v", c.name, r.Route, c.want)
		case c.want != nil && *r.Route != *c.want:
			t.Errorf("%s: route = %+v, want %+v", c.name, *r.Route, *c.want)
		}
		got, ok := stored(t, w, r.Session.ID)
		if ok != c.stored || (ok && got != *c.want) {
			t.Errorf("%s: stored %+v, %v; want %+v, %v", c.name, got, ok, c.want, c.stored)
		}
	}

	if _, err := w.Intents.Register(ctx, ben.P, p, intents.RegisterInput{
		Input: intents.Input{Prompt: "Fix a typo"}, Route: &router.Request{Agent: "cursor"},
	}); err == nil {
		t.Error("an unknown agent registered")
	}

	st, err := stats.NewService(w.App, w.Clock).Project(ctx, p.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := (stats.Routing{Cheap: 2, Frontier: 1, Skipped: 2}); st.Routing != want {
		t.Errorf("routing = %+v, want %+v", st.Routing, want)
	}
	if st, _ := stats.NewService(w.App, w.Clock).Project(ctx, off.ID, 0); st.Routing != (stats.Routing{}) {
		t.Errorf("off project routing = %+v, want none", st.Routing)
	}
}

// A queued intent routes when it starts, on its stored raw prompt. Queue is
// a choice only against one's own active work.
func TestStartRoutesQueuedIntent(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	p := w.Project(t, "web")
	ben := w.User(t, "ben", domain.RoleEngineer)
	lena := w.User(t, "lena", domain.RoleLead)
	if _, err := w.Router.SetConfig(ctx, lena.P, p.ID, router.Config{
		Enabled: true, Models: map[domain.AgentKind]router.Models{domain.AgentClaude: claude},
	}); err != nil {
		t.Fatal(err)
	}
	const prompt = "Fix the typo in the README.md install steps"
	start(t, w, ben, p, prompt, nil)
	w.Clock.Advance(time.Hour) // past the dedup window, so queue is a choice
	q, err := w.Intents.Register(ctx, ben.P, p, intents.RegisterInput{Input: intents.Input{Prompt: prompt}, Resolution: domain.ResolutionQueue})
	if err != nil || q.Intent == nil || q.Intent.Status != domain.IntentQueued || q.Route != nil {
		t.Fatalf("queue = %+v, %v", q, err)
	}
	res, err := w.Intents.Start(ctx, ben.P, *q.Intent, &router.Request{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := router.Route{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey, Tier: domain.TierCheap, Model: claude.Cheap,
		Rule: domain.RuleCheapTerm, Classifier: domain.ClassifierRules}
	if res.Route == nil || *res.Route != want {
		t.Fatalf("start route = %+v, want %+v", res.Route, want)
	}
	if got, ok := stored(t, w, res.Session.ID); !ok || got != want {
		t.Errorf("stored %+v, %v", got, ok)
	}
}

// Every route shape decide makes satisfies the table's checks, including
// no_prompt, which only a queued intent without a stored prompt reaches.
func TestRecordShapes(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	p := w.Project(t, "web")
	ben := w.User(t, "ben", domain.RoleEngineer)
	for _, r := range []router.Route{
		{Agent: domain.AgentOpenCode, Auth: domain.AuthAPIKey, Skipped: domain.SkipNoPrompt},
		{Agent: domain.AgentOpenCode, Auth: domain.AuthSubscription, Skipped: domain.SkipNoPrompt},
		{Agent: domain.AgentCodex, Auth: domain.AuthAPIKey, Tier: domain.TierFrontier, Model: "gpt-5",
			Rule: domain.RuleDefault, Classifier: domain.ClassifierLLM},
	} {
		s, _ := w.Session(t, ben, p.ID)
		tx, err := w.App.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := router.Record(ctx, tx, s.ID, p.ID, w.Clock.Now(), r); err != nil {
			t.Errorf("record %+v: %v", r, err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if got, ok := stored(t, w, s.ID); !ok || got != r {
			t.Errorf("stored %+v, %v; want %+v", got, ok, r)
		}
	}
	// A model on a subscription route breaks the table's checks.
	s, _ := w.Session(t, ben, p.ID)
	tx, err := w.App.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := router.Record(ctx, tx, s.ID, p.ID, w.Clock.Now(), router.Route{Agent: domain.AgentClaude,
		Auth: domain.AuthSubscription, Tier: domain.TierCheap, Model: "m", Rule: domain.RuleShortPrompt,
		Classifier: domain.ClassifierRules}); err == nil {
		t.Error("a subscription route with a model was stored")
	}
}

// A lead turns the router on over the API, and a registration over the API
// gets its route back.
func TestRouterOverHTTP(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	ben := w.User(t, "ben", domain.RoleEngineer)
	lena := w.User(t, "lena", domain.RoleLead)
	path := "/v1/projects/" + p.ID.String() + "/router"

	res := w.Do(t, "GET", path, ben.Token, nil)
	var v router.View
	res.JSON(t, &v)
	if res.Status != http.StatusOK || v.Enabled || v.UpdatedAt != nil || v.LLMAvailable || len(v.Defaults.CheapTerms) == 0 ||
		!strings.Contains(string(res.Body), `"models":{},"frontier_terms":[],"cheap_terms":[]`) {
		t.Fatalf("GET = %d %s", res.Status, res.Body)
	}

	on := map[string]any{"enabled": true, "models": map[string]any{"claude": claude}}
	for _, c := range []struct {
		name, token string
		body        any
		status      int
	}{
		{"engineer", ben.Token, on, http.StatusForbidden},
		{"bad model", lena.Token, map[string]any{"models": map[string]any{"claude": map[string]string{"cheap": "a b", "frontier": "x"}}}, http.StatusBadRequest},
		{"unknown agent", lena.Token, map[string]any{"models": map[string]any{"cursor": claude}}, http.StatusBadRequest},
		{"unknown field", lena.Token, map[string]any{"enabled": true, "proxy": true}, http.StatusBadRequest},
		{"lead", lena.Token, on, http.StatusOK},
	} {
		if res := w.Do(t, "PUT", path, c.token, c.body); res.Status != c.status {
			t.Errorf("%s: PUT = %d %s, want %d", c.name, res.Status, res.Body, c.status)
		}
	}
	var audited int
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT count(*) FROM audit_log WHERE action = 'router.update' AND project_id = $1`,
		p.ID).Scan(&audited); err != nil || audited != 1 {
		t.Errorf("router.update audited %d times, %v", audited, err)
	}

	regPath := "/v1/projects/" + p.ID.String() + "/intents"
	res = w.Do(t, "POST", regPath, ben.Token, map[string]any{
		"prompt": "Fix the typo in README.md", "route": map[string]string{"agent": "claude", "auth": "api_key"},
	})
	var reg struct{ Route json.RawMessage }
	res.JSON(t, &reg)
	if want := `{"agent":"claude","auth":"api_key","tier":"cheap","model":"claude-haiku-4-5","rule":"cheap_term","classifier":"rules"}`; res.Status != http.StatusCreated || string(reg.Route) != want {
		t.Errorf("register = %d %s, want route %s", res.Status, res.Body, want)
	}
	res = w.Do(t, "POST", regPath, ben.Token, map[string]any{"prompt": "Add a dark mode", "route": map[string]string{"agent": "aider"}})
	if res.Status != http.StatusBadRequest {
		t.Errorf("unknown agent register = %d %s", res.Status, res.Body)
	}
}
