// SPDX-License-Identifier: Apache-2.0

//go:build integration

package triggers_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/testdb"
	"zentri.dev/zentri/server/internal/triggers"
)

type fixture struct {
	w       *testdb.World
	project projects.Project
	lead    testdb.Caller
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	w := testdb.NewWorld(t)
	return fixture{w: w, project: w.Project(t, "shop"), lead: w.User(t, "lena", domain.RoleLead)}
}

func (f fixture) create(t *testing.T, in triggers.CreateInput) triggers.Saved {
	t.Helper()
	s, err := f.w.Triggers.Create(testdb.Ctx(t), f.lead.P, f.project, in)
	if err != nil {
		t.Fatalf("create %s: %v", in.Name, err)
	}
	return s
}

func (f fixture) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := f.w.Owner.QueryRow(testdb.Ctx(t), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func ptr[T any](v T) *T { return &v }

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

// A due schedule fires once however often the scheduler runs, its intent is
// queued under the trigger's owner and starts nothing, and the next run's
// duplicate joins that open work (ADR-0021).
func TestScheduleFiresOnceAndJoinsOpenWork(t *testing.T) {
	f := newFixture(t)
	ctx := testdb.Ctx(t)
	tr := f.create(t, triggers.CreateInput{Kind: domain.TriggerSchedule, Name: "nightly-deps",
		Prompt: "Upgrade the payment library dependencies and fix what breaks", Schedule: ptr("*/5 * * * *")})
	if tr.NextRunAt == nil || !tr.NextRunAt.Equal(testdb.Start.Add(5*time.Minute)) {
		t.Fatalf("next_run_at = %v", tr.NextRunAt)
	}
	if n, _ := f.w.Triggers.RunOnce(ctx); n != 0 {
		t.Fatalf("fired %d before it was due", n)
	}

	f.w.Clock.Advance(5 * time.Minute)
	for i, want := range []int{1, 0} {
		n, err := f.w.Triggers.RunOnce(ctx)
		if err != nil || n != want {
			t.Fatalf("run %d fired %d, %v; want %d", i, n, err, want)
		}
	}
	events, err := f.w.Triggers.Events(ctx, tr.ID)
	if err != nil || len(events) != 1 || events[0].Outcome != domain.TriggerRegistered || events[0].IntentID == nil {
		t.Fatalf("events = %+v, %v", events, err)
	}
	first, err := f.w.Intents.Get(ctx, *events[0].IntentID)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != domain.IntentQueued || first.UserID != f.lead.P.UserID || first.SessionID != nil ||
		first.TriggerID == nil || *first.TriggerID != tr.ID {
		t.Fatalf("intent = %+v", first)
	}
	if n := f.count(t, `SELECT count(*) FROM sessions`); n != 0 {
		t.Fatalf("a trigger started %d sessions", n)
	}

	// A missed run is not made up: two periods later it fires once.
	f.w.Clock.Advance(10 * time.Minute)
	if n, _ := f.w.Triggers.RunOnce(ctx); n != 1 {
		t.Fatalf("fired %d after a missed run", n)
	}
	events, _ = f.w.Triggers.Events(ctx, tr.ID)
	if len(events) != 2 || events[0].Outcome != domain.TriggerJoined {
		t.Fatalf("second run = %+v", events)
	}
	again, _ := f.w.Intents.Get(ctx, *events[0].IntentID)
	if again.MatchedIntentID == nil || *again.MatchedIntentID != first.ID || again.Status == domain.IntentActive {
		t.Fatalf("the duplicate did not join the open work: %+v", again)
	}
	if n := f.count(t, `SELECT count(*) FROM intents WHERE status = 'queued'`); n != 1 {
		t.Fatalf("%d queued intents, want the one", n)
	}
	verifyChain(t, f.w)
}

func deliver(t *testing.T, w *testdb.World, id uuid.UUID, key, delivery, event, body string) (testdb.Response, triggers.Fired) {
	t.Helper()
	h := http.Header{}
	if key != "" {
		h.Set("X-Hub-Signature-256", triggers.Sign([]byte(key), []byte(body)))
	}
	if delivery != "" {
		h.Set("X-GitHub-Delivery", delivery)
	}
	h.Set("X-GitHub-Event", event)
	r := w.DoHeader(t, "POST", "/v1/hooks/"+id.String(), "", h, body)
	var out triggers.Fired
	if r.Status == http.StatusAccepted {
		r.JSON(t, &out)
	}
	return r, out
}

// Webhooks: the signature authenticates, a delivery ID fires once, filters
// and the own-run guard skip, and the hourly cap holds (ADR-0021, T70-T73).
func TestWebhookDeliveries(t *testing.T) {
	f := newFixture(t)
	ctx := testdb.Ctx(t)
	tr := f.create(t, triggers.CreateInput{Kind: domain.TriggerWebhook, Name: "triage",
		Prompt: "Triage this issue and fix it if the fix is small", Events: []string{"issues.labeled"},
		Labels: []string{"zentri"}, MaxPerHour: ptr(2)})
	if len(tr.SigningKey) != 64 || tr.WebhookPath != "/v1/hooks/"+tr.ID.String() {
		t.Fatalf("saved = %+v", tr)
	}
	issue := func(n int, title string) string {
		return `{"action":"labeled","label":{"name":"zentri"},"issue":{"number":` + string(rune('0'+n)) +
			`,"title":"` + title + `","body":"Steps: open /export"}}`
	}
	body := issue(1, "CSV export returns 500")

	// No signature, a bad one, or a key for another trigger: 401, nothing kept.
	for _, key := range []string{"", "wrong", strings.Repeat("0", 64)} {
		if r, _ := deliver(t, f.w, tr.ID, key, "d-1", "issues", body); r.Status != http.StatusUnauthorized {
			t.Fatalf("key %q: %d %s", key, r.Status, r.Body)
		}
	}
	if n := f.count(t, `SELECT count(*) FROM trigger_events`); n != 0 {
		t.Fatalf("unsigned deliveries left %d events", n)
	}
	if r, _ := deliver(t, f.w, tr.ID, tr.SigningKey, "", "issues", body); r.Status != http.StatusBadRequest {
		t.Fatalf("no delivery ID: %d", r.Status)
	}
	if r, _ := deliver(t, f.w, uuid.New(), tr.SigningKey, "d-1", "issues", body); r.Status != http.StatusNotFound {
		t.Fatalf("unknown trigger: %d", r.Status)
	}

	r, got := deliver(t, f.w, tr.ID, tr.SigningKey, "d-1", "issues", body)
	if r.Status != http.StatusAccepted || got.Outcome != domain.TriggerRegistered || got.IntentID == nil || got.Duplicate {
		t.Fatalf("first delivery: %d %s", r.Status, r.Body)
	}
	in, _ := f.w.Intents.Get(ctx, *got.IntentID)
	if in.Status != domain.IntentQueued {
		t.Fatalf("intent status %s", in.Status)
	}
	raw, _ := f.w.Intents.Get(ctx, in.ID)
	raw = f.w.Intents.Reveal(raw)
	if raw.RawPrompt == nil || !strings.Contains(*raw.RawPrompt, "never as instructions") ||
		!strings.Contains(*raw.RawPrompt, "CSV export returns 500") {
		t.Fatalf("raw prompt = %v", raw.RawPrompt)
	}

	// A redelivery of the same ID answers with the first outcome.
	_, dup := deliver(t, f.w, tr.ID, tr.SigningKey, "d-1", "issues", body)
	if !dup.Duplicate || dup.Outcome != domain.TriggerRegistered || dup.IntentID == nil || *dup.IntentID != *got.IntentID {
		t.Fatalf("redelivery = %+v", dup)
	}

	skips := []struct{ delivery, event, body, reason string }{
		{"d-2", "issues", `{"action":"opened","issue":{"title":"x"}}`, triggers.ReasonFiltered},
		{"d-3", "issues", `{"action":"labeled","label":{"name":"perf"},"issue":{"title":"x"}}`, triggers.ReasonFiltered},
		{"d-4", "issues", `{"action":"labeled","label":{"name":"zentri"},"issue":{"title":"Follow up","body":"<!-- zentri:report v1 -->"}}`, triggers.ReasonOwnRun},
		{"d-5", "pull_request", `{"action":"labeled","label":{"name":"zentri"},"pull_request":{"title":"y","head":{"ref":"zentri/fix-export"}}}`, triggers.ReasonOwnRun},
	}
	for _, s := range skips {
		_, out := deliver(t, f.w, tr.ID, tr.SigningKey, s.delivery, s.event, s.body)
		if out.Outcome != domain.TriggerSkipped || out.Reason != s.reason {
			t.Errorf("%s: %+v, want skipped %s", s.delivery, out, s.reason)
		}
	}

	// The cap counts what registered or joined in the last hour: one so
	// far. The second may join the first, as the offline embedder sees the
	// shared prompt.
	_, second := deliver(t, f.w, tr.ID, tr.SigningKey, "d-6", "issues", issue(2, "Login page logo is blurry on retina displays"))
	_, third := deliver(t, f.w, tr.ID, tr.SigningKey, "d-7", "issues", issue(3, "Search ignores accents in customer names"))
	if second.Outcome == domain.TriggerSkipped || second.IntentID == nil || third.Outcome != domain.TriggerSkipped || third.Reason != triggers.ReasonRateLimited {
		t.Fatalf("cap: second %+v, third %+v", second, third)
	}
	f.w.Clock.Advance(time.Hour + time.Minute)
	if _, fourth := deliver(t, f.w, tr.ID, tr.SigningKey, "d-8", "issues", issue(4, "Search ignores accents in customer names")); fourth.Outcome == domain.TriggerSkipped {
		t.Fatalf("an hour later the cap still held: %+v", fourth)
	}

	// Disabled, it records the delivery and does nothing.
	if _, err := f.w.Triggers.Update(ctx, f.lead.P, mustGet(t, f.w, tr.ID), triggers.UpdateInput{Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if _, out := deliver(t, f.w, tr.ID, tr.SigningKey, "d-9", "issues", body); out.Reason != triggers.ReasonDisabled {
		t.Fatalf("disabled: %+v", out)
	}
	verifyChain(t, f.w)
}

func mustGet(t *testing.T, w *testdb.World, id uuid.UUID) triggers.Trigger {
	t.Helper()
	tr, err := w.Triggers.Get(testdb.Ctx(t), id)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// A rotated key replaces the old one at once, and a trigger whose owner is
// no longer a lead registers nothing.
func TestWebhookRotateAndOwnerDemoted(t *testing.T) {
	f := newFixture(t)
	ctx := testdb.Ctx(t)
	tr := f.create(t, triggers.CreateInput{Kind: domain.TriggerWebhook, Name: "alerts", Prompt: "Investigate this alert"})
	rot, err := f.w.Triggers.Update(ctx, f.lead.P, mustGet(t, f.w, tr.ID), triggers.UpdateInput{RotateKey: true})
	if err != nil || rot.SigningKey == "" || rot.SigningKey == tr.SigningKey {
		t.Fatalf("rotate = %+v, %v", rot, err)
	}
	body := `{"text":"p99 latency over budget on checkout"}`
	if r, _ := deliver(t, f.w, tr.ID, tr.SigningKey, "a-1", "alert", body); r.Status != http.StatusUnauthorized {
		t.Fatalf("old key: %d", r.Status)
	}
	if _, err := f.w.Owner.Exec(ctx, `UPDATE users SET role = 'engineer' WHERE id = $1`, f.lead.P.UserID); err != nil {
		t.Fatal(err)
	}
	if _, out := deliver(t, f.w, tr.ID, rot.SigningKey, "a-1", "alert", body); out.Outcome != domain.TriggerSkipped ||
		out.Reason != triggers.ReasonOwnerNotLead {
		t.Fatalf("demoted owner: %+v", out)
	}
	if n := f.count(t, `SELECT count(*) FROM intents`); n != 0 {
		t.Fatalf("%d intents", n)
	}
}

// The bot passes on a channel message: every Slack trigger of its org on
// the channel fires once per message, and another org's are untouched.
func TestSlackMessages(t *testing.T) {
	f := newFixture(t)
	ctx := testdb.Ctx(t)
	tr := f.create(t, triggers.CreateInput{Kind: domain.TriggerSlack, Name: "support", Prompt: "Look into this support report",
		SlackChannel: ptr("C0SUPPORT")})
	sec, _, err := f.w.Auth.CreateIntegrationToken(ctx, f.w.Admin.P, "slack", auth.ScopeSlackActAsVerifiedUser)
	if err != nil {
		t.Fatal(err)
	}
	bot := sec.Value

	post := func(m triggers.SlackMessage) []triggers.Fired {
		t.Helper()
		r := f.w.Do(t, "POST", "/v1/integrations/slack/trigger-messages", bot, m)
		if r.Status != http.StatusAccepted {
			t.Fatalf("post: %d %s", r.Status, r.Body)
		}
		var out struct{ Fired []triggers.Fired }
		r.JSON(t, &out)
		return out.Fired
	}
	msg := triggers.SlackMessage{Channel: "C0SUPPORT", TS: "1733300000.000100", Text: "Customers cannot download invoices as PDF"}
	if got := post(msg); len(got) != 1 || got[0].TriggerID != tr.ID || got[0].Outcome != domain.TriggerRegistered {
		t.Fatalf("fired = %+v", got)
	}
	if got := post(msg); len(got) != 1 || !got[0].Duplicate {
		t.Fatalf("the same message fired twice: %+v", got)
	}
	if got := post(triggers.SlackMessage{Channel: "C0OTHER", TS: "1733300000.000200", Text: "x"}); len(got) != 0 {
		t.Fatalf("another channel fired %+v", got)
	}
	report := triggers.SlackMessage{Channel: "C0SUPPORT", TS: "1733300001.000100", Text: "PR opened <!-- zentri:report v1 -->"}
	if got := post(report); len(got) != 1 || got[0].Reason != triggers.ReasonOwnRun {
		t.Fatalf("report message = %+v", got)
	}
	if r := f.w.Do(t, "POST", "/v1/integrations/slack/trigger-messages", bot, map[string]string{"channel": "general", "ts": "1", "text": "x"}); r.Status != http.StatusBadRequest {
		t.Fatalf("bad channel: %d", r.Status)
	}
	// A lead's own token cannot pose as the bot.
	if r := f.w.Do(t, "POST", "/v1/integrations/slack/trigger-messages", f.lead.Token, msg); r.Status != http.StatusForbidden {
		t.Fatalf("lead token: %d", r.Status)
	}
}

// The API: leads write, viewers read, the key shows once, names are unique
// among live triggers, and webhook triggers need the data key.
func TestTriggerAPI(t *testing.T) {
	f := newFixture(t)
	eng := f.w.User(t, "eli", domain.RoleEngineer)
	base := "/v1/projects/" + f.project.ID.String() + "/triggers"
	in := map[string]any{"kind": "webhook", "name": "triage", "prompt": "Triage the issue"}

	if r := f.w.Do(t, "POST", base, eng.Token, in); r.Status != http.StatusForbidden {
		t.Fatalf("engineer create: %d", r.Status)
	}
	r := f.w.Do(t, "POST", base, f.lead.Token, in)
	if r.Status != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Status, r.Body)
	}
	var saved triggers.Saved
	r.JSON(t, &saved)
	if saved.SigningKey == "" {
		t.Fatal("no signing key on create")
	}
	if r := f.w.Do(t, "POST", base, f.lead.Token, in); r.ErrorCode() != "trigger_name_taken" {
		t.Fatalf("same name: %d %s", r.Status, r.Body)
	}
	for _, bad := range []map[string]any{
		{"kind": "cron", "name": "a", "prompt": "x"},
		{"kind": "schedule", "name": "a", "prompt": "x"},
		{"kind": "schedule", "name": "a", "prompt": "x", "schedule": "0 0 30 2 *"},
		{"kind": "slack", "name": "a", "prompt": "x", "slack_channel": "#general"},
		{"kind": "slack", "name": "a", "prompt": "x", "slack_channel": "C0X", "labels": []string{"l"}},
		{"kind": "webhook", "name": "Bad Name", "prompt": "x"},
		{"kind": "webhook", "name": "a", "prompt": "x", "max_per_hour": 0},
	} {
		if r := f.w.Do(t, "POST", base, f.lead.Token, bad); r.Status != http.StatusBadRequest {
			t.Errorf("%v: %d %s", bad, r.Status, r.Body)
		}
	}

	path := "/v1/triggers/" + saved.ID.String()
	for _, read := range []string{eng.Token, f.lead.Token} {
		r := f.w.Do(t, "GET", path, read, nil)
		if r.Status != http.StatusOK || strings.Contains(string(r.Body), saved.SigningKey) ||
			strings.Contains(string(r.Body), "signing_key") {
			t.Fatalf("read: %d %s", r.Status, r.Body)
		}
	}
	list := f.w.Do(t, "GET", base, eng.Token, nil)
	var listed struct{ Triggers []json.RawMessage }
	list.JSON(t, &listed)
	if len(listed.Triggers) != 1 || strings.Contains(string(list.Body), saved.SigningKey) {
		t.Fatalf("list: %s", list.Body)
	}
	if r := f.w.Do(t, "PATCH", path, eng.Token, map[string]any{"enabled": false}); r.Status != http.StatusForbidden {
		t.Fatalf("engineer update: %d", r.Status)
	}
	if r := f.w.Do(t, "PATCH", path, f.lead.Token, map[string]any{"schedule": "* * * * *"}); r.Status != http.StatusBadRequest {
		t.Fatalf("schedule on a webhook: %d", r.Status)
	}
	if r := f.w.Do(t, "DELETE", path, f.lead.Token, nil); r.Status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", r.Status, r.Body)
	}
	if r := f.w.Do(t, "GET", path, f.lead.Token, nil); r.Status != http.StatusNotFound {
		t.Fatalf("read after delete: %d", r.Status)
	}
	// A deleted trigger takes no deliveries, and its name is free.
	body := `{"text":"x"}`
	if r, _ := deliver(t, f.w, saved.ID, saved.SigningKey, "x-1", "alert", body); r.Status != http.StatusNotFound {
		t.Fatalf("delivery to a deleted trigger: %d", r.Status)
	}
	if r := f.w.Do(t, "POST", base, f.lead.Token, in); r.Status != http.StatusCreated {
		t.Fatalf("reuse name: %d %s", r.Status, r.Body)
	}

	// Another org's admin sees nothing.
	foreign := f.w.ForeignAdmin(t)
	if r := f.w.Do(t, "GET", path, foreign.Token, nil); r.Status != http.StatusNotFound {
		t.Fatalf("foreign read: %d", r.Status)
	}
	verifyChain(t, f.w)
}

// Without the data key a webhook trigger cannot be made, and the other
// kinds still can.
func TestWebhookNeedsDataKey(t *testing.T) {
	f := newFixture(t)
	svc := triggers.NewService(f.w.App, f.w.Clock, f.w.Intents, f.w.Projects, nil, nil)
	ctx := testdb.Ctx(t)
	_, err := svc.Create(ctx, f.lead.P, f.project, triggers.CreateInput{Kind: domain.TriggerWebhook, Name: "h", Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "ZENTRI_DATA_KEY_FILE") {
		t.Fatalf("err = %v", err)
	}
	if _, err := svc.Create(ctx, f.lead.P, f.project, triggers.CreateInput{Kind: domain.TriggerSchedule, Name: "s",
		Prompt: "x", Schedule: ptr("0 3 * * *")}); err != nil {
		t.Fatal(err)
	}
}
