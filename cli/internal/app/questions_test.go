// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/client"
)

const (
	bobID      = "01900000-0000-7000-8000-0000000000e2"
	questionID = "01900000-0000-7000-8000-00000000dd01"
	earlierQID = "01900000-0000-7000-8000-00000000dd04"
	decisionID = "01900000-0000-7000-8000-00000000ee01"
)

func questionFix(status string) map[string]any {
	return map[string]any{
		"id": questionID, "project_id": projectID, "session_id": sessionID, "intent_id": intentID,
		"kind": "product", "status": status, "blocking": true,
		"text":         "Should the CSV export include archived rows?",
		"context":      "The reports page lists active rows only.\nArchived rows are kept for a year.",
		"options":      []string{"Yes, all rows", "No, active rows only"},
		"phrased_text": "Do you want archived rows in the CSV file?",
		"phrased_for":  "plain", "phrased_by": "template", "redacted": false,
		"asked_by":     map[string]any{"id": bobID, "handle": "bob"},
		"recipient":    map[string]any{"id": userID, "handle": "alice"},
		"answer_floor": "requester",
		"created_at":   "2026-11-24T08:00:00Z", "remind_at": "2026-11-24T12:00:00Z",
		"escalate_at": "2026-11-24T16:00:00Z", "expire_at": "2026-11-25T08:00:00Z",
	}
}

func answeredFix() map[string]any {
	q := questionFix("answered")
	q["closed_at"] = "2026-11-24T09:00:00Z"
	q["answer"] = map[string]any{
		"id": "01900000-0000-7000-8000-00000000dd02", "source": "reuse", "option": 2,
		"text": "No, active rows only", "redacted": false,
		"reused_from": map[string]any{"answer_id": "01900000-0000-7000-8000-00000000dd03", "question_id": earlierQID, "similarity": 0.93},
		"created_at":  "2026-11-24T09:00:00Z",
	}
	return q
}

func decisionFix(status string) map[string]any {
	return map[string]any{
		"id": decisionID, "project_id": projectID, "session_id": sessionID, "intent_id": intentID,
		"proposed_by":  map[string]any{"id": bobID, "handle": "bob"},
		"title":        "Keep export jobs in a Postgres table",
		"context":      "Exports run longer than a request.",
		"decision":     "Add an export_jobs table and a worker.",
		"consequences": "One more migration.",
		"alternatives": "A queue service.",
		"risk":         "high", "risk_stated": "low", "risk_reason": "the decision names a schema migration",
		"status": status, "supersedes": nil, "redacted": false, "created_at": "2026-11-23T10:00:00Z",
	}
}

func reviewedFix() map[string]any {
	dec := decisionFix("accepted")
	dec["decided_at"] = "2026-11-24T10:00:00Z"
	dec["review"] = map[string]any{
		"id": "01900000-0000-7000-8000-00000000ee02", "reviewer": map[string]any{"id": userID, "handle": "alice"},
		"verdict": "approved", "comment": "Fine for now.", "redacted": false, "created_at": "2026-11-24T10:00:00Z",
	}
	return dec
}

// asDecoded round-trips v through JSON, so maps compare as decoded JSON.
func asDecoded(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func queryOf(t *testing.T, c call) url.Values {
	t.Helper()
	q, err := url.ParseQuery(c.Query)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestQuestionsListsTheOpenOnesYouMayAnswer(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/questions", reply(200, map[string]any{"questions": []any{questionFix("open")}}))

	out, _, err := h.run("questions")
	if err != nil {
		t.Fatal(err)
	}
	calls := h.api.find("GET", "/v1/projects/"+projectID+"/questions")
	if len(calls) != 1 {
		t.Fatalf("list calls = %+v", calls)
	}
	if q := queryOf(t, calls[0]); q.Get("status") != "open" || q.Get("answerable") != "true" || q.Has("mine") {
		t.Fatalf("query = %v, want status=open&answerable=true", q)
	}
	for _, want := range []string{"ID", "BLOCKING", short(questionID), "product", "yes", "@alice", "2h 0m", "Do you want archived rows"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list lacks %q:\n%s", want, out)
		}
	}

	if _, _, err := h.run("questions", "--all", "--mine", "--status", "answered,expired"); err != nil {
		t.Fatal(err)
	}
	calls = h.api.find("GET", "/v1/projects/"+projectID+"/questions")
	if q := queryOf(t, calls[1]); q.Get("status") != "answered,expired" || q.Has("answerable") || q.Get("mine") != "true" {
		t.Fatalf("query = %v, want status=answered,expired&mine=true and no answerable", q)
	}

	_, _, err = h.run("questions", "--status", "closed")
	if err == nil || !strings.Contains(err.Error(), `--status "closed"`) {
		t.Fatalf("err = %v, want a bad --status", err)
	}
}

func TestQuestionsShowGivesTheRecordTheRewriteAndTheReusedAnswer(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/questions", reply(200, map[string]any{"questions": []any{answeredFix()}}))
	h.api.handle("GET /v1/questions/{id}", reply(200, answeredFix()))

	out, _, err := h.run("questions", "show", short(questionID))
	if err != nil {
		t.Fatal(err)
	}
	list := h.api.find("GET", "/v1/projects/"+projectID+"/questions")
	if len(list) != 1 || queryOf(t, list[0]).Get("status") != "open,answered,expired" || queryOf(t, list[0]).Get("limit") != "200" {
		t.Fatalf("a short ID should resolve over every status: %+v", list)
	}
	if got := h.api.find("GET", "/v1/questions/"+questionID); len(got) != 1 {
		t.Fatalf("the suffix did not resolve to the full ID: %+v", got)
	}
	for _, want := range []string{
		"Text (the agent's words, the record):\n  Should the CSV export include archived rows?",
		"Rewrite for a plain reader (by template):\n  Do you want archived rows in the CSV file?",
		"Context:\n  The reports page lists active rows only.\n  Archived rows are kept for a year.",
		"  1) Yes, all rows\n  2) No, active rows only",
		"A requester or above may answer.",
		"Deadlines: remind",
		"reused from question " + short(earlierQID) + ", similarity 0.93",
		"option 2):\n  No, active rows only",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("show lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "zt questions answer") {
		t.Fatalf("an answered question should not offer the answer command:\n%s", out)
	}

	_, _, err = h.run("questions", "show", "dd0")
	if err == nil || !strings.Contains(err.Error(), "at least 4 characters") {
		t.Fatalf("err = %v, want a too-short ID", err)
	}
}

func (h *harness) serveOpenQuestion() {
	h.api.handle("GET /v1/questions/{id}", reply(200, questionFix("open")))
	h.api.handle("POST /v1/questions/{id}/answer", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Option int    `json:"option"`
			Text   string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		q := questionFix("answered")
		text := in.Text
		if in.Option > 0 {
			text = q["options"].([]string)[in.Option-1]
		}
		q["answer"] = map[string]any{"id": "01900000-0000-7000-8000-00000000dd02", "source": "human",
			"answered_by": map[string]any{"id": userID, "handle": "alice"}, "option": in.Option,
			"text": text, "redacted": false, "created_at": "2026-11-24T10:00:00Z"}
		writeReply(w, 200, q)
	})
}

func (h *harness) answers() []call {
	return h.api.find("POST", "/v1/questions/"+questionID+"/answer")
}

func TestQuestionsAnswerByOptionOrText(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveOpenQuestion()

	out, _, err := h.run("questions", "answer", questionID, "--option", "2")
	if err != nil {
		t.Fatal(err)
	}
	if a := h.answers(); len(a) != 1 || !reflect.DeepEqual(a[0].Body, map[string]any{"option": float64(2)}) {
		t.Fatalf("answers = %+v, want one with option 2 only", a)
	}
	if !strings.Contains(out, "Answered question "+short(questionID)+": No, active rows only") {
		t.Fatalf("stdout = %q", out)
	}
	if list := h.api.find("GET", "/v1/projects/"+projectID+"/questions"); len(list) != 0 {
		t.Fatalf("a full ID needs no list: %+v", list)
	}

	if _, _, err := h.run("questions", "answer", questionID, "--text", "Only rows from this year"); err != nil {
		t.Fatal(err)
	}
	if a := h.answers(); len(a) != 2 || !reflect.DeepEqual(a[1].Body, map[string]any{"text": "Only rows from this year"}) {
		t.Fatalf("answers = %+v, want a second one with the text only", a)
	}

	_, _, err = h.run("questions", "answer", questionID, "--option", "3")
	if err == nil || !strings.Contains(err.Error(), "options 1-2") || len(h.answers()) != 2 {
		t.Fatalf("err = %v, want an out-of-range option refused before any answer", err)
	}
	_, _, err = h.run("questions", "answer", questionID, "--option", "1", "--text", "x")
	if err == nil || len(h.answers()) != 2 {
		t.Fatalf("err = %v, want --option and --text refused together", err)
	}
}

func TestQuestionsAnswerWithoutAFlagOffATerminalExitsTwo(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveOpenQuestion()

	_, _, err := h.run("questions", "answer", questionID)
	if ExitCode(err) != ExitDecision || !strings.Contains(err.Error(), "--option N") || !strings.Contains(err.Error(), "--text TEXT") {
		t.Fatalf("exit %d, err %v; want 2 naming --option and --text", ExitCode(err), err)
	}
	h.tty = true
	_, _, err = h.run("questions", "answer", questionID, "--json")
	if ExitCode(err) != ExitDecision {
		t.Fatalf("exit %d, err %v; --json should never ask", ExitCode(err), err)
	}
	if n := h.api.count(); n != 0 {
		t.Fatalf("%d requests; the refusal should come before any", n)
	}
}

func TestQuestionsAnswerOnATerminalReadsAPickOrFreeText(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveOpenQuestion()
	h.tty = true

	h.stdin = "9\n2\n"
	_, errOut, err := h.run("questions", "answer", questionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Should the CSV export include archived rows?", "2) No, active rows only", "Answer with 1-2", "There is no option 9."} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, errOut)
		}
	}
	if a := h.answers(); len(a) != 1 || !reflect.DeepEqual(a[0].Body, map[string]any{"option": float64(2)}) {
		t.Fatalf("answers = %+v, want option 2", a)
	}

	h.stdin = "only this year's rows\n"
	if _, _, err := h.run("questions", "answer", questionID); err != nil {
		t.Fatal(err)
	}
	if a := h.answers(); len(a) != 2 || !reflect.DeepEqual(a[1].Body, map[string]any{"text": "only this year's rows"}) {
		t.Fatalf("answers = %+v, want the free text", a)
	}

	h.stdin = ""
	_, _, err = h.run("questions", "answer", questionID)
	if ExitCode(err) != ExitDecision || len(h.answers()) != 2 {
		t.Fatalf("exit %d, err %v; end of input should exit 2 without answering", ExitCode(err), err)
	}
}

func TestQuestionsAnswerShowsTheServersRefusal(t *testing.T) {
	for _, tc := range []struct {
		status    int
		code, msg string
		extra     string
	}{
		{409, client.CodeQuestionClosed, "question was answered by @carol", "zt questions show " + short(questionID)},
		{403, client.CodeForbidden, "a product question needs a requester or above", ""},
	} {
		t.Run(tc.code, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.api.handle("GET /v1/questions/{id}", reply(200, questionFix("open")))
			h.api.handle("POST /v1/questions/{id}/answer", func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, tc.status, tc.code, tc.msg)
			})
			_, _, err := h.run("questions", "answer", questionID, "--option", "1")
			if ExitCode(err) != ExitError || !strings.Contains(err.Error(), tc.msg) || !strings.Contains(err.Error(), tc.extra) {
				t.Fatalf("exit %d, err %v; want 1 with the server's message", ExitCode(err), err)
			}
		})
	}

	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/questions/{id}", reply(200, answeredFix()))
	_, _, err := h.run("questions", "answer", questionID, "--text", "late")
	if err == nil || !strings.Contains(err.Error(), "is answered, not open") || len(h.answers()) != 0 {
		t.Fatalf("err = %v, want a closed question refused before posting", err)
	}
}

func (h *harness) serveProposedDecision() {
	h.api.handle("GET /v1/decisions/{id}", reply(200, decisionFix("proposed")))
	h.api.handle("POST /v1/decisions/{id}/review", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Verdict, Comment string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		dec := reviewedFix()
		if in.Verdict == client.VerdictRejected {
			dec["status"] = "rejected"
		}
		writeReply(w, 200, dec)
	})
}

func (h *harness) reviews() []call {
	return h.api.find("POST", "/v1/decisions/"+decisionID+"/review")
}

func TestDecisionsApproveWithYes(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveProposedDecision()

	out, _, err := h.run("decisions", "approve", decisionID, "--yes", "--comment", "Fine for now.")
	if err != nil {
		t.Fatal(err)
	}
	if r := h.reviews(); len(r) != 1 || !reflect.DeepEqual(r[0].Body, map[string]any{"verdict": "approved", "comment": "Fine for now."}) {
		t.Fatalf("reviews = %+v", r)
	}
	if !strings.Contains(out, "Decision "+short(decisionID)+" is accepted: Keep export jobs in a Postgres table") {
		t.Fatalf("stdout = %q", out)
	}

	_, _, err = h.run("decisions", "approve", decisionID, "--yes", "--comment", strings.Repeat("x", client.MaxReviewComment+1))
	if err == nil || !strings.Contains(err.Error(), "--comment is 1025 bytes") || len(h.reviews()) != 1 {
		t.Fatalf("err = %v, want a long comment refused before any review", err)
	}
}

func TestDecisionsReviewAsksOnlyOnATerminal(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveProposedDecision()

	_, _, err := h.run("decisions", "reject", decisionID)
	if ExitCode(err) != ExitDecision || !strings.Contains(err.Error(), "--yes") || h.api.count() != 0 {
		t.Fatalf("exit %d, err %v, %d requests; want 2 naming --yes before any request", ExitCode(err), err, h.api.count())
	}

	h.tty = true
	h.stdin = "n\n"
	_, errOut, err := h.run("decisions", "reject", decisionID)
	if err != nil || !strings.Contains(errOut, "Reject decision "+short(decisionID)+"? [y/N]") || !strings.Contains(errOut, "Nothing changed.") {
		t.Fatalf("err %v, stderr:\n%s", err, errOut)
	}
	if len(h.reviews()) != 0 {
		t.Fatal("a no should not review")
	}

	h.stdin = "y\n"
	if _, _, err := h.run("decisions", "reject", decisionID); err != nil {
		t.Fatal(err)
	}
	if r := h.reviews(); len(r) != 1 || r[0].Body["verdict"] != "rejected" || r[0].Body["comment"] != nil {
		t.Fatalf("reviews = %+v, want one rejection without a comment", r)
	}
}

func TestDecisionsReviewShowsTheServersRefusal(t *testing.T) {
	for _, tc := range []struct {
		status    int
		code, msg string
		extra     string
	}{
		{403, client.CodeForbidden, "the proposer may not review their own decision", ""},
		{409, client.CodeDecisionNotProposed, "decision was already approved by @carol", "zt decisions show " + short(decisionID)},
	} {
		t.Run(tc.code, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.api.handle("GET /v1/decisions/{id}", reply(200, decisionFix("proposed")))
			h.api.handle("POST /v1/decisions/{id}/review", func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, tc.status, tc.code, tc.msg)
			})
			_, _, err := h.run("decisions", "approve", decisionID, "--yes")
			if ExitCode(err) != ExitError || !strings.Contains(err.Error(), tc.msg) || !strings.Contains(err.Error(), tc.extra) {
				t.Fatalf("exit %d, err %v; want 1 with the server's message", ExitCode(err), err)
			}
		})
	}
}

func TestDecisionsListAndShow(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/decisions", reply(200, map[string]any{"decisions": []any{decisionFix("proposed")}}))
	h.api.handle("GET /v1/decisions/{id}", reply(200, reviewedFix()))

	out, _, err := h.run("decisions", "--q", "export jobs", "--limit", "5", "--status", "proposed")
	if err != nil {
		t.Fatal(err)
	}
	q := queryOf(t, h.api.find("GET", "/v1/projects/"+projectID+"/decisions")[0])
	if q.Get("q") != "export jobs" || q.Get("limit") != "5" || q.Get("status") != "proposed" {
		t.Fatalf("query = %v", q)
	}
	for _, want := range []string{"RISK", short(decisionID), "proposed", "high", "@bob", "1d 0h", "Keep export jobs"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list lacks %q:\n%s", want, out)
		}
	}

	out, _, err = h.run("decisions", "show", decisionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Decision " + short(decisionID) + ": Keep export jobs in a Postgres table",
		"Risk: high, raised from low (the decision names a schema migration)",
		"Proposed by @bob from session " + short(sessionID),
		"Decision:\n  Add an export_jobs table and a worker.",
		"Alternatives:\n  A queue service.",
		"Review: approved by @alice",
		"Comment:\n  Fine for now.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("show lacks %q:\n%s", want, out)
		}
	}
}

func TestStatsSaysEachMetric(t *testing.T) {
	h := newHarness(t)
	h.login()
	stats := map[string]any{
		"project_id": projectID, "days": 7, "since": "2026-11-17T10:00:00Z", "until": "2026-11-24T10:00:00Z",
		"duplicates_prevented": 4, "conflicts_avoided": 3, "answers_reused": 2,
		"time_to_answer": map[string]any{"count": 9, "median_seconds": 720, "p90_seconds": 3900},
		"questions":      map[string]any{"open": 1, "answered": 9, "expired": 1},
		"decisions":      map[string]any{"pending": 1, "approved": 2, "rejected": 0, "auto_accepted": 5},
		"routing":        map[string]any{"cheap": 6, "frontier": 2, "skipped": 3},
		"retros_opened":  1,
		"skills": []any{
			map[string]any{"version": "0123456789abcdef01234567", "sessions": 12, "repeat_questions": 3, "refused_claims": 1},
			map[string]any{"version": "unknown", "sessions": 2, "repeat_questions": 0, "refused_claims": 0},
		},
	}
	h.api.handle("GET /v1/projects/{id}/stats", reply(200, stats))

	out, _, err := h.run("stats", "--days", "7")
	if err != nil {
		t.Fatal(err)
	}
	if q := queryOf(t, h.api.find("GET", "/v1/projects/"+projectID+"/stats")[0]); q.Get("days") != "7" {
		t.Fatalf("query = %v, want days=7", q)
	}
	for _, want := range []string{
		"web, last 7 days",
		"Duplicates prevented: 4\n  Tasks that matched",
		"Conflicts avoided: 3\n  ",
		"Answers reused: 2\n  ",
		"Time to answer: median 12m, 90th percentile 1h 5m, over 9 answers\n  ",
		"Questions: 1 open, 9 answered, 1 expired\n  ",
		"Decisions: 1 pending review, 2 approved, 0 rejected, 5 accepted as low risk\n  ",
		"Model routing: 6 cheap, 2 frontier, 3 on the agent's own model\n  ",
		"Retros opened: 1\n  Retro runs",
		"Skills, by the version each session ran:\n" +
			"  VERSION                   SESSIONS  REPEAT QUESTIONS  REFUSED CLAIMS\n" +
			"  0123456789abcdef01234567  12        3                 1\n" +
			"  unknown                   2         0                 0\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("stats lack %q:\n%s", want, out)
		}
	}

	out, _, err = h.run("stats", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, asDecoded(t, stats)) {
		t.Fatalf("--json = %v, want the server's stats %v", got, asDecoded(t, stats))
	}
	if q := queryOf(t, h.api.find("GET", "/v1/projects/"+projectID+"/stats")[1]); q.Has("days") {
		t.Fatalf("query = %v, want the server's default days", q)
	}
}

func TestStatsSaysOneAnswer(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/stats", reply(200, map[string]any{
		"project_id": projectID, "days": 30, "since": "2026-10-25T10:00:00Z", "until": "2026-11-24T10:00:00Z",
		"time_to_answer": map[string]any{"count": 1, "median_seconds": 4, "p90_seconds": 4},
	}))
	out, _, err := h.run("stats")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Time to answer: median 4s, 90th percentile 4s, over 1 answer\n"; !strings.Contains(out, want) {
		t.Fatalf("stats lack %q:\n%s", want, out)
	}
}

// The factory section prints each runner metric, and says unavailable,
// never zero, for a metric with no data source (ADR-0025).
func TestStatsSaysFactoryMetrics(t *testing.T) {
	base := func() map[string]any {
		return map[string]any{
			"project_id": projectID, "days": 30, "since": "2026-10-25T10:00:00Z", "until": "2026-11-24T10:00:00Z",
			"time_to_answer": map[string]any{"count": 0}, "skills": []any{},
			"duplicates_prevented": 0, "conflicts_avoided": 0, "answers_reused": 0, "retros_opened": 0,
			"questions": map[string]any{"open": 0, "answered": 0, "expired": 0},
			"decisions": map[string]any{"pending": 0, "approved": 0, "rejected": 0, "auto_accepted": 0},
			"routing":   map[string]any{"cheap": 0, "frontier": 0, "skipped": 0},
		}
	}
	full := base()
	full["factory"] = map[string]any{
		"runs": map[string]any{"total": 5, "requests": 4, "max_per_request": 2,
			"outcomes":       map[string]any{"done": 1, "needs_human": 1, "failed": 1, "lost": 1, "running": 1, "unknown": 0},
			"provider_kinds": map[string]any{"user": 4, "service": 1}},
		"pull_requests": map[string]any{"pending": 1, "opened": 2, "dead": 0},
		"lead_time": map[string]any{
			"request_to_pr":    map[string]any{"count": 2, "p50_seconds": 600, "p90_seconds": 3600},
			"pr_to_merge":      map[string]any{"count": 1, "p50_seconds": 1800, "p90_seconds": 1800},
			"request_to_merge": map[string]any{"count": 0},
		},
		"merges": map[string]any{"auto": 3, "human": 1, "other": 0, "closed_unmerged": 2},
		"human_review": map[string]any{"merged_with_approval": 1, "merged_without_approval": 3, "reviews": 4,
			"ready_to_approval": map[string]any{"count": 1, "p50_seconds": 540, "p90_seconds": 540}},
	}
	empty := base()
	empty["factory"] = map[string]any{
		"runs": map[string]any{"total": 0, "requests": 0, "max_per_request": 0,
			"outcomes":       map[string]any{"done": 0, "needs_human": 0, "failed": 0, "lost": 0, "running": 0, "unknown": 0},
			"provider_kinds": map[string]any{"user": 0, "service": 0}},
		"pull_requests": map[string]any{"pending": 0, "opened": 0, "dead": 0},
		"lead_time":     map[string]any{"request_to_pr": map[string]any{"count": 0}, "pr_to_merge": nil, "request_to_merge": nil},
		"merges":        nil, "human_review": nil,
	}
	for _, tc := range []struct {
		name  string
		stats map[string]any
		want  []string
	}{
		{"full", full, []string{
			"Runs: 5 for 4 requests, at most 2 for one request\n",
			"Run outcomes: 1 done, 1 needs a person, 1 failed, 1 lost, 1 running\n",
			"Runs by credential: 4 on a person's own, 1 on the project's service credential\n",
			"Run pull requests: 2 opened, 1 waiting for the GitHub App, 0 given up\n",
			"Request to pull request: median 10m, 90th percentile 1h 0m, over 2 pull requests\n",
			"Pull request to merge: median 30m, 90th percentile 30m, over 1 merge\n",
			"Request to merge: none in the window\n",
			"Merges: 3 auto-merged, 1 merged by a person, 0 merged by a bot, 2 closed unmerged\n",
			"Human review: 1 merged with an approval, 3 without, 4 reviews\n",
			"Ready to last approval: median 9m, 90th percentile 9m, over 1 approval\n",
		}},
		{"no GitHub events", empty, []string{
			"Request to pull request: none in the window\n",
			"Pull request to merge: unavailable: the GitHub App has reported no pull request event",
			"Merges: unavailable: the GitHub App has reported no pull request event",
			"Human review: unavailable: the GitHub App has reported no review",
			"Ready to last approval: unavailable\n",
		}},
		{"old coordinator", base(), []string{"Factory metrics: unavailable: the coordinator is older than M9 G\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.api.handle("GET /v1/projects/{id}/stats", reply(200, tc.stats))
			out, _, err := h.run("stats")
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Fatalf("stats lack %q:\n%s", want, out)
				}
			}
			if tc.name != "full" && strings.Contains(out, "Merges: 0") {
				t.Fatalf("an unavailable metric printed as zero:\n%s", out)
			}
			out, _, err = h.run("stats", "--json")
			if err != nil {
				t.Fatal(err)
			}
			var got any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, asDecoded(t, tc.stats)) {
				t.Fatalf("--json = %v, want the server's stats %v", got, asDecoded(t, tc.stats))
			}
		})
	}
}

func TestQuestionAndDecisionJSONIsTheServersObject(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/questions", reply(200, map[string]any{"questions": []any{answeredFix()}}))
	h.api.handle("GET /v1/questions/{id}", reply(200, answeredFix()))
	h.api.handle("GET /v1/projects/{id}/decisions", reply(200, map[string]any{"decisions": []any{}}))
	h.api.handle("GET /v1/decisions/{id}", reply(200, reviewedFix()))

	for _, tc := range []struct {
		args []string
		want any
	}{
		{[]string{"questions", "--json"}, map[string]any{"questions": []any{answeredFix()}}},
		{[]string{"questions", "show", questionID, "--json"}, answeredFix()},
		{[]string{"decisions", "--json"}, map[string]any{"decisions": []any{}}},
		{[]string{"decisions", "show", decisionID, "--json"}, reviewedFix()},
	} {
		out, _, err := h.run(tc.args...)
		if err != nil {
			t.Fatal(err)
		}
		var got any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("zt %v printed no JSON: %v\n%s", tc.args, err, out)
		}
		if want := asDecoded(t, tc.want); !reflect.DeepEqual(got, want) {
			t.Fatalf("zt %v:\n got %v\nwant %v", tc.args, got, want)
		}
	}
}

func TestQuestionAndDecisionTextCannotDriveTheTerminal(t *testing.T) {
	h := newHarness(t)
	h.login()
	q := answeredFix()
	q["text"] = "archived\x1b[31m rows?\r\n\x1b]0;owned\x07"
	q["phrased_text"] = "old rows\x1b[2J?"
	q["context"] = "ctx\x1b[31m"
	q["options"] = []string{"yes\x1b[31m", "no"}
	q["recipient"] = map[string]any{"id": userID, "handle": "alice\x1b[31m"}
	q["answer"].(map[string]any)["text"] = "no\x1b[31m"
	dec := reviewedFix()
	dec["title"] = "jobs\x1b[31m"
	dec["risk_reason"] = "migration\x1b[31m"
	dec["review"].(map[string]any)["comment"] = "ok\x1b[31m"
	h.api.handle("GET /v1/projects/{id}/questions", reply(200, map[string]any{"questions": []any{q}}))
	h.api.handle("GET /v1/questions/{id}", reply(200, q))
	h.api.handle("GET /v1/projects/{id}/decisions", reply(200, map[string]any{"decisions": []any{dec}}))
	h.api.handle("GET /v1/decisions/{id}", reply(200, dec))

	var printed strings.Builder
	for _, args := range [][]string{
		{"questions", "--status", "answered"},
		{"questions", "show", questionID},
		{"decisions"},
		{"decisions", "show", decisionID},
	} {
		out, errOut, err := h.run(args...)
		if err != nil {
			t.Fatal(err)
		}
		printed.WriteString(out + errOut)
	}
	if !strings.Contains(printed.String(), "archived [31m rows?") || !strings.Contains(printed.String(), "jobs [31m") {
		t.Fatalf("the text is not shown, cleaned:\n%q", printed.String())
	}
	if strings.ContainsAny(printed.String(), "\x1b\x07\r") {
		t.Fatalf("a control character reached the terminal:\n%q", printed.String())
	}
}

func noticeOf(t *testing.T, kind string, payload map[string]any) client.UserNotice {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return client.UserNotice{Kind: kind, Payload: b}
}

func TestNoticeTextNamesTheCommandForQuestionsAndDecisions(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		payload map[string]any
		want    string
	}{
		{client.NoticeQuestionAsked, map[string]any{"question_id": questionID, "question": "Archived rows?", "by": "bob", "reminder": true},
			"Reminder: @bob's agent asks you question " + short(questionID) + " (zt questions answer " + questionID + "): Archived rows?"},
		{client.NoticeQuestionEscalated, map[string]any{"question_id": questionID, "question": "Archived rows?", "to": "carol"},
			"Question " + short(questionID) + " to @carol is still unanswered (zt questions answer " + questionID + "): Archived rows?"},
		{client.NoticeQuestionAnswered, map[string]any{"question_id": questionID, "answer": "No", "source": "reuse"},
			"An earlier answer fits question " + short(questionID) + " (zt questions show " + questionID + "): No"},
		{client.NoticeQuestionAnswered, map[string]any{"question_id": questionID, "answer": "No", "source": "human", "by": "carol"},
			"@carol answered question " + short(questionID)},
		{client.NoticeQuestionExpired, map[string]any{"question_id": questionID, "question": "Archived rows?"},
			"Nobody answered question " + short(questionID) + " in time (zt questions show " + questionID + ")"},
		{client.NoticeDecisionPending, map[string]any{"decision_id": decisionID, "title": "Export jobs", "by": "bob"},
			"Decision " + short(decisionID) + " from @bob's agent needs a review (zt decisions show " + decisionID + ", then approve or reject): Export jobs"},
		{client.NoticeDecisionDecided, map[string]any{"decision_id": decisionID, "title": "Export jobs", "by": "carol", "verdict": "rejected"},
			"@carol rejected decision " + short(decisionID) + " (zt decisions show " + decisionID + "): Export jobs"},
		{client.NoticeDecisionDecided, map[string]any{"decision_id": "../../v1/x\x1b[31m", "title": "t", "by": "carol"},
			"decision_decided notice from @carol."},
		{client.NoticeQuestionAsked, map[string]any{"question_id": questionID, "question": "rows\x1b]0;owned\x07?", "by": "bob\x1b[2J"},
			"@bob [2J's agent asks you question"},
	} {
		got := noticeText(noticeOf(t, tc.kind, tc.payload))
		if !strings.Contains(got, tc.want) {
			t.Fatalf("%s notice = %q, want it to hold %q", tc.kind, got, tc.want)
		}
		if strings.ContainsAny(got, "\x1b\x07\r\n") {
			t.Fatalf("%s notice holds a control character: %q", tc.kind, got)
		}
	}
}
