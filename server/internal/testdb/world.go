// SPDX-License-Identifier: Apache-2.0

//go:build integration

package testdb

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/api"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/automerge"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/kb"
	"zentri.dev/zentri/server/internal/mergecheck"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/notify"
	"zentri.dev/zentri/server/internal/plans"
	"zentri.dev/zentri/server/internal/prd"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/report"
	"zentri.dev/zentri/server/internal/router"
	"zentri.dev/zentri/server/internal/runners"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/slack"
	"zentri.dev/zentri/server/internal/stats"
	"zentri.dev/zentri/server/internal/store"
	"zentri.dev/zentri/server/internal/telemetry"
	"zentri.dev/zentri/server/internal/triggers"
)

// Start is where every World's fake clock begins.
var Start = time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)

// World is a coordinator wired to a fresh database through the
// least-privilege app role, with a fake clock and a bootstrapped admin.
type World struct {
	*DB
	Clock    *clock.Fake
	Logs     *SyncBuffer
	Metrics  *telemetry.Metrics
	Auth     *auth.Service
	Projects *projects.Service
	Claims   *claims.Service
	Sessions *sessions.Service
	Notices  *notices.Service
	// Intents uses the offline hash embedder, no LLM, and DataKey, so raw
	// prompts are stored. IntentsWith builds one with other models, and
	// UseModels serves the API with them.
	Intents    *intents.Service
	Plans      *plans.Service
	MergeCheck *mergecheck.Service
	// Questions and Decisions use Intents and hand their notices to
	// Channel. Questions has no phraser, so every question uses the
	// template. PRD and Context embed with Intents. Stats reads and writes
	// the World's database.
	Questions *questions.Service
	Decisions *decisions.Service
	PRD       *prd.Service
	Context   *kb.Service
	Stats     *stats.Service
	// Router has no model for the tiebreak. Intents routes through it.
	Router *router.Service
	// Notifier hands committed notices to Channel, which records them.
	Notifier *notify.Notifier
	Channel  *Recorder
	// Slack holds Slack links and the outbox, with the default retry base.
	Slack *slack.Service
	// Triggers registers through Intents and seals webhook keys with
	// DataKey.
	Triggers *triggers.Service
	// Report and Automerge serve ADR-0020 and ADR-0022.
	Report    *report.Service
	Automerge *automerge.Service
	// Runners serves ADR-0019 and auto-dispatches Triggers' intents.
	Runners *runners.Service

	// Admin is the bootstrap admin of the default org.
	Admin Caller
	// BootstrapOutput is what Bootstrap printed to stdout.
	BootstrapOutput string

	api *api.Server
	log *slog.Logger
}

// DataKey is the raw-prompt key every World's intents service holds. It is a
// fixed test value, not a secret.
var DataKey = bytes.Repeat([]byte{0x5a}, 32)

// IntentsWith builds an intents service on the World's database, clock,
// metrics, and logs. A nil Embedder means the hash embedder, and a nil
// Sealer means one holding DataKey. A nil Router means the World's.
func (w *World) IntentsWith(t testing.TB, cfg intents.Config) *intents.Service {
	t.Helper()
	if cfg.Sealer == nil {
		s, err := intents.NewSealer(DataKey)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Sealer = s
	}
	if cfg.Router == nil {
		cfg.Router = w.Router
	}
	return intents.NewService(w.App, w.Clock, cfg, w.Metrics, w.log)
}

// UseModels rebuilds the World's intents, plans, questions, and decisions
// services, and the API that serves them, with cfg's models. Rate limits
// start over.
func (w *World) UseModels(t testing.TB, cfg intents.Config) {
	t.Helper()
	w.Intents = w.IntentsWith(t, cfg)
	w.Plans = plans.NewService(w.App, w.Clock, w.Intents, w.log)
	w.Questions = questions.NewService(w.App, w.Clock, questions.Config{Intents: w.Intents, Notifier: w.Notifier}, w.log)
	w.Decisions = decisions.NewService(w.App, w.Clock, decisions.Config{Intents: w.Intents, Notifier: w.Notifier}, w.log)
	w.PRD = prd.NewService(w.App, w.Clock, w.Intents, w.log)
	w.Context = kb.NewService(w.App, w.Clock, w.Intents, w.log)
	sealer, err := intents.NewSealer(DataKey)
	if err != nil {
		t.Fatal(err)
	}
	w.Report = report.NewService(w.App)
	w.Automerge = automerge.NewService(w.App, w.Clock, w.MergeCheck, w.Report, w.Sessions)
	w.Triggers = triggers.NewService(w.App, w.Clock, w.Intents, w.Projects, sealer, w.log)
	w.Runners = runners.NewService(w.App, w.Clock, w.Intents, w.Router, w.Sessions, w.log)
	w.Triggers.SetDispatcher(w.Runners)
	w.api = api.New(api.Deps{
		DB: w.App, Auth: w.Auth, Projects: w.Projects, Sessions: w.Sessions, Claims: w.Claims,
		Notices: w.Notices, Intents: w.Intents, Plans: w.Plans, MergeCheck: w.MergeCheck,
		Questions: w.Questions, Decisions: w.Decisions, PRD: w.PRD, Context: w.Context, Stats: w.Stats,
		Router: w.Router, Metrics: w.Metrics, Log: w.log, Clock: w.Clock,
		Slack: w.Slack, Report: w.Report, Triggers: w.Triggers, Automerge: w.Automerge,
		Runners: w.Runners,
	})
}

// Recorder is a notify.Channel that keeps every message it is sent.
type Recorder struct {
	mu  sync.Mutex
	got []notify.Message
}

// Name implements notify.Channel.
func (r *Recorder) Name() string { return "recorder" }

// Send implements notify.Channel.
func (r *Recorder) Send(_ context.Context, m notify.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, m)
	return nil
}

// Messages returns what the channel got so far. Call World.Notifier.Wait
// first.
func (r *Recorder) Messages() []notify.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]notify.Message(nil), r.got...)
}

// Caller is a token and the principal it authenticates as.
type Caller struct {
	Token string
	P     auth.Principal
}

// Ctx is a context for one test step.
func Ctx(t testing.TB) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

var adminTokenFormat = regexp.MustCompile(`zt_a_[0-9A-Za-z]{43}`)

// NewWorld builds a World. It skips the test when no database is set.
func NewWorld(t testing.TB) *World {
	t.Helper()
	db := New(t)
	w := &World{DB: db, Clock: clock.NewFake(Start), Logs: &SyncBuffer{}, Metrics: telemetry.NewMetrics()}
	log := telemetry.NewLogger(w.Logs, slog.LevelDebug)
	w.Auth = auth.NewService(db.App, w.Clock, log)
	w.Projects = projects.NewService(db.App, w.Clock)
	w.Claims = claims.NewService(db.App, w.Clock, w.Metrics)
	w.Sessions = sessions.NewService(db.App, w.Clock, w.Claims, w.Metrics, log)
	w.Notices = notices.NewService(db.App, w.Clock)
	w.MergeCheck = mergecheck.NewService(db.App, w.Clock)
	w.Stats = stats.NewService(db.App, w.Clock)
	w.Router = router.NewService(db.App, w.Clock, nil)
	w.Slack = slack.NewService(db.App, w.Clock, w.Metrics, nil, slack.DefaultRetryBase)
	w.Channel = &Recorder{}
	w.Notifier = notify.New(log, w.Channel)
	w.log = log
	w.UseModels(t, intents.Config{})

	var out bytes.Buffer
	res, err := w.Auth.Bootstrap(Ctx(t), "", &out)
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if !res.Created || !res.Generated {
		t.Fatalf("bootstrap = %+v, want a created, generated admin", res)
	}
	w.BootstrapOutput = out.String()
	tok := adminTokenFormat.FindString(w.BootstrapOutput)
	if tok == "" {
		t.Fatal("bootstrap printed no admin token")
	}
	w.Admin = w.Caller(t, tok)
	return w
}

// Caller authenticates token.
func (w *World) Caller(t testing.TB, token string) Caller {
	t.Helper()
	p, err := w.Auth.Authenticate(Ctx(t), token)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	return Caller{Token: token, P: p}
}

// User creates a user with role, redeems an invite for it, and returns the
// user token.
func (w *World) User(t testing.TB, handle string, role domain.Role) Caller {
	t.Helper()
	ctx := Ctx(t)
	u, err := w.Auth.CreateUser(ctx, w.Admin.P, auth.NewUser{Handle: handle, Role: role})
	if err != nil {
		t.Fatalf("create user %s: %v", handle, err)
	}
	inv, err := w.Auth.CreateInvite(ctx, w.Admin.P, u.ID)
	if err != nil {
		t.Fatalf("invite %s: %v", handle, err)
	}
	r, err := w.Auth.RedeemInvite(ctx, inv.Code, "test")
	if err != nil {
		t.Fatalf("redeem %s: %v", handle, err)
	}
	return w.Caller(t, r.Token)
}

// Project creates a project in the default org.
func (w *World) Project(t testing.TB, name string) projects.Project {
	t.Helper()
	p, err := w.Projects.Create(Ctx(t), w.Admin.P.Actor(), w.Admin.P.OrgID, name, projects.Settings{})
	if err != nil {
		t.Fatalf("create project %s: %v", name, err)
	}
	return p
}

// Session starts a session for owner in project and returns it with its
// session token.
func (w *World) Session(t testing.TB, owner Caller, projectID uuid.UUID) (sessions.Session, Caller) {
	t.Helper()
	c, err := w.Sessions.Create(Ctx(t), owner.P.Actor(), owner.P.OrgID, owner.P.UserID, projectID)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	return c.Session, w.Caller(t, c.Token)
}

// ForeignAdmin creates a second org with its own admin and returns that
// admin's token. It writes through the owner pool, since the API has no way
// to create an org.
func (w *World) ForeignAdmin(t testing.TB) Caller {
	t.Helper()
	ctx := Ctx(t)
	now := w.Clock.Now()
	orgID, userID, tokenID := store.NewID(), store.NewID(), store.NewID()
	sec, err := auth.NewToken(domain.TokenAdmin)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO orgs (id, name, created_at) VALUES ($1, 'elsewhere', $2)`, []any{orgID, now}},
		{`INSERT INTO users (id, org_id, handle, role, created_at) VALUES ($1, $2, 'admin', 'admin', $3)`, []any{userID, orgID, now}},
		{`INSERT INTO user_profiles (user_id, display_name, updated_at) VALUES ($1, 'Elsewhere admin', $2)`, []any{userID, now}},
		{`INSERT INTO tokens (id, org_id, kind, hash, display_prefix, label, user_id, scopes, created_at)
		  VALUES ($1, $2, 'admin', $3, $4, 'foreign', $5, '{*}', $6)`, []any{tokenID, orgID, sec.Hash, sec.DisplayPrefix, userID, now}},
	} {
		if _, err := w.Owner.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("foreign org fixture: %v", err)
		}
	}
	return w.Caller(t, sec.Value)
}

// Response is one HTTP answer.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// JSON decodes the body into v.
func (r Response) JSON(t testing.TB, v any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		t.Fatalf("decode %s: %v", r.Body, err)
	}
}

// ErrorCode is the error.code of an error body, or "".
func (r Response) ErrorCode() string {
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(r.Body, &e)
	return e.Error.Code
}

// Server serves the world's API over a real loopback listener, for clients
// that need a URL. It closes when the test ends.
func (w *World) Server(t testing.TB) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(w.api)
	t.Cleanup(srv.Close)
	return srv
}

// Do sends one request to the API. body is marshaled to JSON unless it is
// nil or a string.
func (w *World) Do(t testing.TB, method, path, token string, body any) Response {
	t.Helper()
	return w.DoHeader(t, method, path, token, nil, body)
}

// DoHeader is Do with more request headers.
func (w *World) DoHeader(t testing.TB, method, path, token string, header http.Header, body any) Response {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req := httptest.NewRequestWithContext(Ctx(t), method, path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if rd != nil && header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	rec := httptest.NewRecorder()
	w.api.ServeHTTP(rec, req)
	return Response{Status: rec.Code, Header: rec.Header(), Body: rec.Body.Bytes()}
}

// SyncBuffer is a bytes.Buffer that is safe for concurrent writers.
type SyncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *SyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *SyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
