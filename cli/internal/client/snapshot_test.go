// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"zentri.dev/zentri/pkg/symbols"
)

func TestCreateSnapshotSendsTheContractShapeAndReadsOverlaps(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sessions/s1/snapshots" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"snapshot_id":"sn1","created_at":"2026-01-01T00:00:00Z","redacted":false,
			"overlaps":[{"kind":"overlap_symbol","session_id":"s2","user_handle":"ben",
			"symbol":{"kind":"func","name":"ParseInvoice","path":"api/invoice.go"},
			"other":{"kind":"func","name":"ParseInvoice","path":"billing/parse.go","source":"snapshot"},"similarity":1.0}],
			"digest":"Zentri notices: 1"}`)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "zt_s_FAKE-test-token")
	in := SnapshotInput{
		BaseCommit: "0123456789abcdef0123456789abcdef01234567",
		Numstat:    []NumstatEntry{{Path: "api/invoice.go", Added: 12, Deleted: 3}, {Path: "logo.png", Binary: true}},
		Symbols:    []symbols.Symbol{{Kind: symbols.Func, Name: "ParseInvoice", Normalized: "parse_invoice", Path: "api/invoice.go", Lang: "go"}},
		Patch:      "diff --git a/api/invoice.go b/api/invoice.go\n",
	}
	res, err := c.CreateSnapshot(context.Background(), "s1", in)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"base_commit", "numstat", "symbols", "patch", "patch_truncated"} {
		if _, ok := got[k]; !ok {
			t.Errorf("body lacks %q: %v", k, got)
		}
	}
	ns := got["numstat"].([]any)
	if bin := ns[1].(map[string]any); bin["binary"] != true || bin["added"] != 0.0 || bin["deleted"] != 0.0 {
		t.Errorf("binary entry = %v", bin)
	}
	if sym := got["symbols"].([]any)[0].(map[string]any); sym["kind"] != "func" || sym["normalized"] != "parse_invoice" {
		t.Errorf("symbol = %v", sym)
	}
	if res.SnapshotID != "sn1" || len(res.Overlaps) != 1 {
		t.Fatalf("result = %+v", res)
	}
	o := res.Overlaps[0]
	if o.Kind != NoticeOverlapSymbol || o.UserHandle != "ben" || o.Other.Source != SourceSnapshot || o.Other.Path != "billing/parse.go" || o.Similarity != 1 {
		t.Errorf("overlap = %+v", o)
	}
}

func TestStartIntentReadsTheSessionTokenAndWaitedOn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/intents/i1/start" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"registered":true,"check":{"classification":"new"},
			"intent":{"id":"i1","status":"active"},"session":{"id":"s1","status":"starting"},
			"token":"zt_s_FAKE-started","token_info":{"id":"t1","kind":"session"},
			"waited_on":{"intent_id":"i0","status":"done"}}`)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "zt_u_FAKE-test-token")
	res, err := c.StartIntent(context.Background(), "i1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Registered || res.Intent.ID != "i1" || res.Session.ID != "s1" || res.Token != "zt_s_FAKE-started" {
		t.Errorf("result = %+v", res.IntentRegistered)
	}
	if res.WaitedOn == nil || res.WaitedOn.IntentID != "i0" || res.WaitedOn.Status != IntentDone {
		t.Errorf("waited_on = %+v", res.WaitedOn)
	}
}

func TestStartIntentNotQueuedIsAnErrorWithItsCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"intent_not_queued","message":"intent is active"}}`)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "zt_u_FAKE-test-token")
	_, err := c.StartIntent(context.Background(), "i1", nil, "")
	if !HasCode(err, CodeIntentNotQueued) {
		t.Fatalf("err = %v, want code %s", err, CodeIntentNotQueued)
	}
}
