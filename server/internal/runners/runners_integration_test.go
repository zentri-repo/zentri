// SPDX-License-Identifier: Apache-2.0

//go:build integration

package runners_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/runners"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/testdb"
	"zentri.dev/zentri/server/internal/triggers"
)

type fixture struct {
	w       *testdb.World
	project projects.Project
	lead    testdb.Caller
	// req owns the intents: a requester's registration is always queued.
	req    testdb.Caller
	runner runners.Runner
	// tok is the runner's zt_r_ token.
	tok string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	w := testdb.NewWorld(t)
	f := fixture{w: w, project: w.Project(t, "shop"), lead: w.User(t, "lena", domain.RoleLead),
		req: w.User(t, "rita", domain.RoleRequester)}
	f.runner, f.tok = f.register(t, "build-1", "team", "rita-key")
	return f
}

func (f fixture) register(t *testing.T, name string, providers ...string) (runners.Runner, string) {
	t.Helper()
	reg, err := f.w.Runners.Register(testdb.Ctx(t), f.w.Admin.P, runners.RegisterInput{Name: name,
		Agents: []domain.AgentKind{domain.AgentClaude}, ProjectIDs: []uuid.UUID{f.project.ID}, Providers: providers})
	if err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	if !strings.HasPrefix(reg.Token, "zt_r_") {
		t.Fatalf("runner token %q", reg.Token[:5])
	}
	return reg.Runner, reg.Token
}

// Distinct vocabularies, so no two intents match each other.
var topics = []string{
	"Rotate the payment gateway webhook signing keys",
	"Translate the onboarding emails into Portuguese",
	"Speed up the nightly invoice PDF renderer",
	"Add dark mode to the analytics dashboard charts",
	"Migrate avatar uploads from local disk to object storage",
	"Fix flaky timezone handling in recurring calendar events",
	"Document the GraphQL pagination cursors for partners",
	"Replace the homegrown CSV parser with encoding/csv",
	"Audit Terraform modules for unpinned provider versions",
	"Throttle password reset mails per IP address",
	"Compress product thumbnails with AVIF at build time",
	"Expose warehouse stock levels through gRPC streaming",
	"Retire the legacy SOAP shipping-label integration",
	"Add Prometheus histograms to the checkout latency path",
	"Write fuzz tests for the coupon-code tokenizer",
	"Localize currency symbols in exported spreadsheets",
	"Shard the search indexer by tenant region",
	"Let admins impersonate customers with an audit banner",
	"Purge orphaned S3 multipart uploads weekly",
	"Upgrade the Kotlin Android client to Compose navigation",
	"Debounce autocomplete queries in the mobile store locator",
	"Encrypt backup archives with age before offsite copy",
}

// queued registers a queued intent of the requester's.
func (f fixture) queued(t *testing.T, i int) intents.Intent {
	t.Helper()
	reg, err := f.w.Intents.Register(testdb.Ctx(t), f.req.P, f.project,
		intents.RegisterInput{Input: intents.Input{Prompt: topics[i]}})
	if err != nil || !reg.Registered || reg.Intent.Status != domain.IntentQueued {
		t.Fatalf("register %d: %+v %v", i, reg, err)
	}
	return *reg.Intent
}

func (f fixture) intent(t *testing.T, id uuid.UUID) intents.Intent {
	t.Helper()
	in, err := f.w.Intents.Get(testdb.Ctx(t), id)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func (f fixture) mapOwn(t *testing.T, name string) {
	t.Helper()
	if _, err := f.w.Runners.SetMapping(testdb.Ctx(t), f.req.P, f.runner, domain.AgentClaude, &name); err != nil {
		t.Fatal(err)
	}
}

// service names "team" the project's service provider for claude.
func (f fixture) service(t *testing.T, dailyCap int) {
	t.Helper()
	body := fmt.Sprintf(`{"service_provider":{"providers":{"claude":"team"},"daily_cap":%d,"expires_at":%q}}`,
		dailyCap, testdb.Start.Add(30*24*time.Hour).Format(time.RFC3339))
	res := f.w.Do(t, "PATCH", "/v1/projects/"+f.project.ID.String()+"/dispatch", f.lead.Token, json.RawMessage(body))
	if res.Status != http.StatusOK {
		t.Fatalf("service provider: %d %s", res.Status, res.Body)
	}
}

func (f fixture) dispatch(t *testing.T, id uuid.UUID) runners.Dispatched {
	t.Helper()
	res := f.w.Do(t, "POST", "/v1/intents/"+id.String()+"/dispatch", f.lead.Token, map[string]any{"agent": "claude"})
	if res.Status != http.StatusOK {
		t.Fatalf("dispatch: %d %s", res.Status, res.Body)
	}
	var d runners.Dispatched
	res.JSON(t, &d)
	return d
}

func (f fixture) lease(t *testing.T, tok string) *runners.Lease {
	t.Helper()
	res := f.w.Do(t, "POST", "/v1/runners/"+f.runner.ID.String()+"/lease?wait_seconds=0", tok, map[string]any{})
	switch res.Status {
	case http.StatusNoContent:
		return nil
	case http.StatusOK:
		var l runners.Lease
		res.JSON(t, &l)
		return &l
	}
	t.Fatalf("lease: %d %s", res.Status, res.Body)
	return nil
}

func (f fixture) finish(t *testing.T, sid uuid.UUID, body any) testdb.Response {
	t.Helper()
	return f.w.Do(t, "POST", fmt.Sprintf("/v1/runners/%s/runs/%s/finish", f.runner.ID, sid), f.tok, body)
}

func (f fixture) heartbeat(t *testing.T, sid uuid.UUID) testdb.Response {
	t.Helper()
	return f.w.Do(t, "POST", fmt.Sprintf("/v1/runners/%s/runs/%s/heartbeat", f.runner.ID, sid), f.tok,
		map[string]any{"activity": "editing"})
}

func (f fixture) notices(t *testing.T, kind domain.NoticeKind) []map[string]any {
	t.Helper()
	list, err := f.w.Notices.ListUser(testdb.Ctx(t), f.req.P.UserID, false)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, n := range list {
		if n.Kind == kind {
			var p map[string]any
			if err := json.Unmarshal(n.Payload, &p); err != nil {
				t.Fatal(err)
			}
			out = append(out, p)
		}
	}
	return out
}

func verifyChain(t *testing.T, w *testdb.World) {
	t.Helper()
	rep, err := audit.Verify(testdb.Ctx(t), w.App)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK() {
		t.Fatalf("audit chain broken at seq %d: %s", rep.BrokenSeq, rep.Reason)
	}
}

// A dispatch of an intent whose owner mapped their own provider resolves
// to it; the runner leases it with the prompt and a session token, runs it,
// and finishes it done; the owner hears (ADR-0019).
func TestDispatchLeaseRunFinish(t *testing.T) {
	f := newFixture(t)
	in := f.queued(t, 0)

	res := f.w.Do(t, "POST", "/v1/intents/"+in.ID.String()+"/dispatch", f.lead.Token, map[string]any{})
	if res.Status != http.StatusConflict || res.ErrorCode() != "no_provider" {
		t.Fatalf("dispatch without a provider: %d %s", res.Status, res.Body)
	}
	if f.lease(t, f.tok) != nil {
		t.Fatal("leased an undispatched intent")
	}

	f.mapOwn(t, "rita-key")
	d := f.dispatch(t, in.ID)
	if d.ProviderKind != domain.ProviderUser || d.ProviderName != "rita-key" || d.RunnerID == nil || *d.RunnerID != f.runner.ID ||
		d.Dispatch != domain.DispatchApproved || !d.ExpiresAt.Equal(testdb.Start.Add(runners.ApprovalTTL)) {
		t.Fatalf("dispatched %+v", d)
	}
	res = f.w.Do(t, "POST", "/v1/intents/"+in.ID.String()+"/dispatch", f.lead.Token, map[string]any{})
	if res.ErrorCode() != "already_dispatched" {
		t.Fatalf("second dispatch: %d %s", res.Status, res.Body)
	}

	l := f.lease(t, f.tok)
	if l == nil || l.IntentID != in.ID || l.Prompt != topics[0] || !strings.HasPrefix(l.Token, "zt_s_") ||
		l.ProviderName != "rita-key" || l.ProjectName != "shop" || !l.DeadlineAt.Equal(testdb.Start.Add(runners.RunDeadline)) {
		t.Fatalf("lease %+v", l)
	}
	if got := f.intent(t, in.ID); got.Status != domain.IntentActive || got.Dispatch != domain.DispatchLeased {
		t.Fatalf("leased intent %s/%s", got.Status, got.Dispatch)
	}
	if f.lease(t, f.tok) != nil {
		t.Fatal("leased one intent twice")
	}
	// The session token is the owner's, in the project.
	if p := f.w.Caller(t, l.Token).P; p.UserID != f.req.P.UserID || p.SessionID != l.SessionID {
		t.Fatalf("session principal %+v", p)
	}

	// Another runner's token cannot touch the run.
	other, otherTok := f.register(t, "build-2", "team")
	res = f.w.Do(t, "POST", fmt.Sprintf("/v1/runners/%s/runs/%s/heartbeat", f.runner.ID, l.SessionID), otherTok, map[string]any{})
	if res.Status != http.StatusForbidden {
		t.Fatalf("other runner on this runner's path: %d", res.Status)
	}
	res = f.w.Do(t, "POST", fmt.Sprintf("/v1/runners/%s/runs/%s/heartbeat", other.ID, l.SessionID), otherTok, map[string]any{})
	if res.Status != http.StatusNotFound {
		t.Fatalf("other runner on its own path: %d", res.Status)
	}

	res = f.heartbeat(t, l.SessionID)
	var sess sessions.Session
	res.JSON(t, &sess)
	if res.Status != http.StatusOK || sess.Status != domain.SessionRunning || sess.Run == nil || sess.Run.RunnerID != f.runner.ID {
		t.Fatalf("heartbeat: %d %s", res.Status, res.Body)
	}
	if got := f.intent(t, in.ID); got.Dispatch != domain.DispatchStarted {
		t.Fatalf("dispatch after heartbeat: %s", got.Dispatch)
	}

	own := "zentri/run-" + l.SessionID.String()[28:]
	for _, b := range []string{"main", "zentri/rotate-keys", "zentri/run-0123abcd", own + "/x", "zentri/Run-" + l.SessionID.String()[28:]} {
		if res := f.finish(t, l.SessionID, map[string]any{"outcome": "done", "branch": b}); res.Status != http.StatusBadRequest {
			t.Fatalf("branch %q, not the session's own (T86): %d", b, res.Status)
		}
	}
	res = f.finish(t, l.SessionID, map[string]any{"outcome": "done", "branch": own})
	if res.Status != http.StatusOK {
		t.Fatalf("finish: %d %s", res.Status, res.Body)
	}
	if got := f.intent(t, in.ID); got.Status != domain.IntentDone {
		t.Fatalf("intent after finish: %s", got.Status)
	}
	if n := f.notices(t, domain.NoticeRunFinished); len(n) != 1 || n[0]["branch"] != own || n[0]["outcome"] != "done" {
		t.Fatalf("run_finished notices %v", n)
	}
	if res := f.heartbeat(t, l.SessionID); res.Status != http.StatusNotFound {
		t.Fatalf("heartbeat after finish: %d", res.Status)
	}
	verifyChain(t, f.w)
}

// The service provider resolves when the owner mapped none, within its
// daily cap; an approval no runner leases lapses back to the queue.
func TestServiceProviderCapAndExpiry(t *testing.T) {
	f := newFixture(t)
	a, b := f.queued(t, 1), f.queued(t, 2)

	far := fmt.Sprintf(`{"service_provider":{"providers":{"claude":"team"},"daily_cap":1,"expires_at":%q}}`,
		testdb.Start.Add(91*24*time.Hour).Format(time.RFC3339))
	if res := f.w.Do(t, "PATCH", "/v1/projects/"+f.project.ID.String()+"/dispatch", f.lead.Token, json.RawMessage(far)); res.Status != http.StatusBadRequest {
		t.Fatalf("a service provider past 90 days: %d %s", res.Status, res.Body)
	}
	f.service(t, 1)
	if d := f.dispatch(t, a.ID); d.ProviderKind != domain.ProviderService || d.ProviderName != "team" || d.RunnerID != nil {
		t.Fatalf("dispatched %+v", d)
	}
	res := f.w.Do(t, "POST", "/v1/intents/"+b.ID.String()+"/dispatch", f.lead.Token, map[string]any{})
	if res.ErrorCode() != "service_cap" {
		t.Fatalf("past the service cap: %d %s", res.Status, res.Body)
	}

	f.w.Clock.Advance(runners.ApprovalTTL)
	if n, err := f.w.Runners.SweepOnce(testdb.Ctx(t)); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if got := f.intent(t, a.ID); got.Status != domain.IntentQueued || got.Dispatch != domain.DispatchNone {
		t.Fatalf("lapsed intent %s/%s", got.Status, got.Dispatch)
	}
	if n := f.notices(t, domain.NoticeDispatchExpired); len(n) != 1 || n[0]["intent_id"] != a.ID.String() {
		t.Fatalf("dispatch_expired notices %v", n)
	}
	// The lapsed approval no longer counts, so b dispatches.
	f.dispatch(t, b.ID)

	// A service provider no runner of the project holds resolves nothing.
	if _, err := f.w.Runners.Retire(testdb.Ctx(t), f.w.Admin.P, f.runner); err != nil {
		t.Fatal(err)
	}
	f.w.Clock.Advance(runners.ApprovalTTL)
	if _, err := f.w.Runners.SweepOnce(testdb.Ctx(t)); err != nil {
		t.Fatal(err)
	}
	res = f.w.Do(t, "POST", "/v1/intents/"+a.ID.String()+"/dispatch", f.lead.Token, map[string]any{})
	if res.ErrorCode() != "no_provider" {
		t.Fatalf("service provider on no runner: %d %s", res.Status, res.Body)
	}
	verifyChain(t, f.w)
}

// A project runs at most ConcurrentRuns runner sessions at once and
// RunsPerDay in any 24 hours.
func TestRunCaps(t *testing.T) {
	f := newFixture(t)
	f.service(t, 1000)
	var ids []uuid.UUID
	for i := range runners.ConcurrentRuns + 1 {
		in := f.queued(t, i)
		f.dispatch(t, in.ID)
		ids = append(ids, in.ID)
	}
	var leases []*runners.Lease
	for range runners.ConcurrentRuns {
		l := f.lease(t, f.tok)
		if l == nil {
			t.Fatal("no lease under the concurrency cap")
		}
		leases = append(leases, l)
	}
	if f.lease(t, f.tok) != nil {
		t.Fatal("leased past the concurrency cap")
	}
	if res := f.finish(t, leases[0].SessionID, map[string]any{"outcome": "failed"}); res.Status != http.StatusOK {
		t.Fatalf("finish: %d %s", res.Status, res.Body)
	}
	if got := f.intent(t, leases[0].IntentID); got.Status != domain.IntentAbandoned {
		t.Fatalf("failed run's intent: %s", got.Status)
	}
	if l := f.lease(t, f.tok); l == nil || l.IntentID != ids[runners.ConcurrentRuns] {
		t.Fatalf("lease after a run ended: %+v", l)
	}

	// Four runs so far; approvals count toward the day too.
	for i := runners.ConcurrentRuns + 1; i < runners.RunsPerDay; i++ {
		f.dispatch(t, f.queued(t, i).ID)
	}
	res := f.w.Do(t, "POST", "/v1/intents/"+f.queued(t, runners.RunsPerDay).ID.String()+"/dispatch", f.lead.Token, map[string]any{})
	if res.ErrorCode() != "run_cap" {
		t.Fatalf("past the daily cap: %d %s", res.Status, res.Body)
	}
}

// A run that goes silent is abandoned and its intent requeued,
// undispatched; needs_human requeues too, with one notice and no run_lost.
func TestLostAndNeedsHumanRequeue(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	a, b := f.queued(t, 3), f.queued(t, 4)
	f.dispatch(t, a.ID)
	f.dispatch(t, b.ID)
	la, lb := f.lease(t, f.tok), f.lease(t, f.tok)
	f.heartbeat(t, la.SessionID)
	f.heartbeat(t, lb.SessionID)

	if res := f.finish(t, lb.SessionID, map[string]any{"outcome": "needs_human"}); res.Status != http.StatusOK {
		t.Fatalf("needs_human: %d %s", res.Status, res.Body)
	}
	if got := f.intent(t, lb.IntentID); got.Status != domain.IntentQueued || got.Dispatch != domain.DispatchNone {
		t.Fatalf("needs_human intent %s/%s", got.Status, got.Dispatch)
	}

	f.w.Clock.Advance(sessions.RunnerAbandonAfter + time.Second)
	if res, err := f.w.Sessions.SweepOnce(testdb.Ctx(t)); err != nil || res.Abandoned != 1 {
		t.Fatalf("sweep: %+v %v", res, err)
	}
	if got := f.intent(t, la.IntentID); got.Status != domain.IntentQueued || got.Dispatch != domain.DispatchNone {
		t.Fatalf("lost run's intent %s/%s", got.Status, got.Dispatch)
	}
	if n := f.notices(t, domain.NoticeRunLost); len(n) != 1 || n[0]["intent_id"] != la.IntentID.String() {
		t.Fatalf("run_lost notices %v", n)
	}
	if n := f.notices(t, domain.NoticeRunFinished); len(n) != 1 || n[0]["outcome"] != "needs_human" {
		t.Fatalf("run_finished notices %v", n)
	}
	// A requeued intent dispatches again.
	f.dispatch(t, la.IntentID)
	verifyChain(t, f.w)
}

// A run past its deadline is abandoned however often it heartbeats.
func TestRunDeadline(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	in := f.queued(t, 5)
	f.dispatch(t, in.ID)
	l := f.lease(t, f.tok)
	for f.w.Clock.Now().Before(l.DeadlineAt) {
		if res := f.heartbeat(t, l.SessionID); res.Status != http.StatusOK {
			t.Fatalf("heartbeat: %d %s", res.Status, res.Body)
		}
		f.w.Clock.Advance(time.Minute)
	}
	if res, err := f.w.Sessions.SweepOnce(testdb.Ctx(t)); err != nil || res.Abandoned != 1 {
		t.Fatalf("sweep past the deadline: %+v %v", res, err)
	}
	if got := f.intent(t, in.ID); got.Status != domain.IntentQueued {
		t.Fatalf("intent past the deadline: %s", got.Status)
	}
	if n := f.notices(t, domain.NoticeRunLost); len(n) != 1 || n[0]["reason"] != "deadline" {
		t.Fatalf("run_lost notices %v", n)
	}
}

// A trigger a lead listed for auto-dispatch dispatches its new intents with
// no person, until the setting expires.
func TestAutoDispatch(t *testing.T) {
	f := newFixture(t)
	ctx := testdb.Ctx(t)
	expr := "*/5 * * * *"
	tr, err := f.w.Triggers.Create(ctx, f.lead.P, f.project, triggers.CreateInput{Kind: domain.TriggerSchedule,
		Name: "nightly", Prompt: topics[6], Schedule: &expr})
	if err != nil {
		t.Fatal(err)
	}
	f.service(t, 1000)
	body := fmt.Sprintf(`{"auto_dispatch":{"triggers":[%q],"agent":"claude","expires_at":%q}}`,
		tr.ID, testdb.Start.Add(time.Hour).Format(time.RFC3339))
	if res := f.w.Do(t, "PATCH", "/v1/projects/"+f.project.ID.String()+"/dispatch", f.lead.Token, json.RawMessage(body)); res.Status != http.StatusOK {
		t.Fatalf("auto_dispatch: %d %s", res.Status, res.Body)
	}
	bad := fmt.Sprintf(`{"auto_dispatch":{"triggers":[%q],"agent":"claude","expires_at":%q}}`,
		uuid.New(), testdb.Start.Add(time.Hour).Format(time.RFC3339))
	if res := f.w.Do(t, "PATCH", "/v1/projects/"+f.project.ID.String()+"/dispatch", f.lead.Token, json.RawMessage(bad)); res.Status != http.StatusBadRequest {
		t.Fatalf("auto_dispatch of a foreign trigger: %d %s", res.Status, res.Body)
	}

	f.w.Clock.Advance(5 * time.Minute)
	if n, err := f.w.Triggers.RunOnce(ctx); err != nil || n != 1 {
		t.Fatalf("fire: %d %v", n, err)
	}
	l := f.lease(t, f.tok)
	if l == nil || l.Prompt != topics[6] || l.ProviderName != "team" {
		t.Fatalf("auto-dispatched lease %+v", l)
	}
	var auto bool
	if err := f.w.Owner.QueryRow(ctx, `SELECT (detail->>'auto')::boolean FROM audit_log WHERE action = 'intent.dispatch'`).Scan(&auto); err != nil || !auto {
		t.Fatalf("intent.dispatch audit auto=%v %v", auto, err)
	}
	if res := f.finish(t, l.SessionID, map[string]any{"outcome": "done"}); res.Status != http.StatusOK {
		t.Fatalf("finish: %d", res.Status)
	}

	// Past its expiry the trigger still fires, but nothing dispatches.
	f.w.Clock.Advance(time.Hour)
	if n, err := f.w.Triggers.RunOnce(ctx); err != nil || n != 1 {
		t.Fatalf("fire after expiry: %d %v", n, err)
	}
	if f.lease(t, f.tok) != nil {
		t.Fatal("auto-dispatched after the setting expired")
	}
	verifyChain(t, f.w)
}

// A mapping names only a provider the runner reported. Retiring a runner
// revokes its token and drops its mappings.
func TestMappingAndRetire(t *testing.T) {
	f := newFixture(t)
	eng := f.w.User(t, "eve", domain.RoleEngineer)
	path := "/v1/runners/" + f.runner.ID.String() + "/mappings/claude"
	if res := f.w.Do(t, "PUT", path, eng.Token, map[string]any{"provider": "nope"}); res.ErrorCode() != "unknown_provider" {
		t.Fatalf("unknown provider: %d %s", res.Status, res.Body)
	}
	if res := f.w.Do(t, "PUT", "/v1/runners/"+f.runner.ID.String()+"/mappings/gpt", eng.Token, map[string]any{"provider": "team"}); res.Status != http.StatusBadRequest {
		t.Fatalf("unknown agent: %d %s", res.Status, res.Body)
	}
	if res := f.w.Do(t, "PUT", path, eng.Token, map[string]any{"provider": "team"}); res.Status != http.StatusOK {
		t.Fatalf("map: %d %s", res.Status, res.Body)
	}

	// The runner drops the name; resolution skips the stale mapping.
	res := f.w.Do(t, "PUT", "/v1/runners/"+f.runner.ID.String()+"/providers", f.tok, map[string]any{"providers": []string{"rita-key"}})
	if res.Status != http.StatusOK {
		t.Fatalf("report providers: %d %s", res.Status, res.Body)
	}

	res = f.w.Do(t, "DELETE", "/v1/runners/"+f.runner.ID.String(), f.w.Admin.Token, nil)
	var r runners.Runner
	res.JSON(t, &r)
	if res.Status != http.StatusOK || r.RetiredAt == nil || len(r.ProjectIDs) != 0 {
		t.Fatalf("retire: %d %s", res.Status, res.Body)
	}
	if res := f.w.Do(t, "POST", "/v1/runners/"+f.runner.ID.String()+"/lease", f.tok, map[string]any{}); res.Status != http.StatusUnauthorized {
		t.Fatalf("retired runner's token: %d", res.Status)
	}
	var n int
	if err := f.w.Owner.QueryRow(testdb.Ctx(t), `SELECT count(*) FROM runner_user_providers WHERE runner_id = $1`, f.runner.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("mappings after retire: %d %v", n, err)
	}
	if res := f.w.Do(t, "PUT", path, eng.Token, map[string]any{"provider": "rita-key"}); res.ErrorCode() != "runner_retired" {
		t.Fatalf("map on a retired runner: %d %s", res.Status, res.Body)
	}
	verifyChain(t, f.w)
}

// One runner holds at most one lease call at a time, so a stolen token
// cannot open a second stream beside the real runner's (ADR-0019, T82).
func TestOneLeaseCallPerRunner(t *testing.T) {
	f := newFixture(t)
	path := "/v1/runners/" + f.runner.ID.String() + "/lease?wait_seconds=3"
	first := make(chan int, 1)
	go func() { first <- f.w.Do(t, "POST", path, f.tok, map[string]any{}).Status }()
	// The token's rate limit runs on the test's frozen clock, so space the
	// tries: 20 of them stay inside its burst.
	refused := false
	for i := 0; i < 20 && !refused; i++ {
		time.Sleep(100 * time.Millisecond)
		res := f.w.Do(t, "POST", "/v1/runners/"+f.runner.ID.String()+"/lease?wait_seconds=0", f.tok, map[string]any{})
		switch {
		case res.Status == http.StatusConflict && res.ErrorCode() == "lease_in_progress":
			refused = true
		case res.Status != http.StatusNoContent:
			t.Fatalf("second lease: %d %s", res.Status, res.Body)
		}
	}
	if got := <-first; got != http.StatusNoContent {
		t.Fatalf("first lease: %d", got)
	}
	if !refused {
		t.Fatal("a second lease call ran beside one in flight")
	}
	// Once the first call returns, the runner may lease again.
	if f.lease(t, f.tok) != nil {
		t.Fatal("leased with nothing dispatched")
	}
}
