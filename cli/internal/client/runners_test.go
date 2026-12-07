// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRunnerCalls(t *testing.T) {
	var got []string
	var bodies []map[string]any
	lease := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer zt_r_test" {
			t.Errorf("%s %s: authorization %q", r.Method, r.URL, r.Header.Get("Authorization"))
		}
		got = append(got, r.Method+" "+r.URL.RequestURI())
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		bodies = append(bodies, m)
		switch {
		case r.URL.Path == "/v1/runners/r1/lease" && lease == http.StatusNoContent:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/runners/r1/lease":
			_, _ = io.WriteString(w, `{"session_id":"s1","token":"zt_s_x","agent":"claude","git_provider":"github","deadline_at":"2026-12-06T12:00:00Z","route":{"agent":"claude","auth":"api_key","model":"m"}}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL, "zt_r_test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if _, err := c.ReportProviders(ctx, "r1", nil); err != nil {
		t.Fatal(err)
	}
	l, err := c.LeaseRun(ctx, "r1", 25*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if l == nil || l.SessionID != "s1" || *l.GitProvider != "github" || l.Route.Model != "m" || l.Route.Auth != "api_key" {
		t.Fatalf("lease = %+v", l)
	}
	lease = http.StatusNoContent
	if l, err := c.LeaseRun(ctx, "r1", 0); err != nil || l != nil {
		t.Fatalf("empty lease = %+v, %v", l, err)
	}
	act := "pushing"
	if err := c.HeartbeatRun(ctx, "r1", "s1", &act); err != nil {
		t.Fatal(err)
	}
	branch := "zentri/run-0000bb01"
	if err := c.FinishRun(ctx, "r1", "s1", OutcomeDone, &branch, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.FinishRun(ctx, "r1", "s1", OutcomeNeedsHuman, nil, ""); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"PUT /v1/runners/r1/providers",
		"POST /v1/runners/r1/lease?wait_seconds=25",
		"POST /v1/runners/r1/lease?wait_seconds=0",
		"POST /v1/runners/r1/runs/s1/heartbeat",
		"POST /v1/runners/r1/runs/s1/finish",
		"POST /v1/runners/r1/runs/s1/finish",
	}
	if len(got) != len(want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("call %d = %q, want %q", i, got[i], want[i])
		}
	}
	if p, ok := bodies[0]["providers"].([]any); !ok || len(p) != 0 {
		t.Errorf("providers body = %v, want an empty list", bodies[0])
	}
	if bodies[3]["activity"] != "pushing" {
		t.Errorf("heartbeat body = %v", bodies[3])
	}
	if bodies[4]["outcome"] != "done" || bodies[4]["branch"] != branch {
		t.Errorf("finish body = %v", bodies[4])
	}
	if v, ok := bodies[5]["branch"]; !ok || v != nil {
		t.Errorf("needs_human finish body = %v, want branch null", bodies[5])
	}
}
