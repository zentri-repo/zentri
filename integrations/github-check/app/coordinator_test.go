// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"zentri.dev/zentri/integrations/github-check/app"
)

const testIntegrationToken = "zt_i_Test0123456789"

func newCoordinator(t *testing.T, h http.HandlerFunc) (*app.CoordinatorClient, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL + "/base")
	if err != nil {
		t.Fatal(err)
	}
	c := app.NewCoordinatorClient(u, app.NewSecret(testIntegrationToken))
	c.RetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	return c, &calls
}

func TestMergeCheckRequestShape(t *testing.T) {
	c, _ := newCoordinator(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/base/v1/projects/"+testProject+"/merge-check" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+testIntegrationToken || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("headers = %v", r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		const want = `{"head_ref":"zentri/login-abcdef12","head_sha":"` + testHeadSHA + `","base_ref":"main","pull_request":7,"files":[]}`
		if string(b) != want {
			t.Errorf("body = %s\nwant  %s", b, want)
		}
		_, _ = io.WriteString(w, `{"conclusion":"failure","summary":"1 problem","session_id":"s-1",
			"findings":[{"rule":"held","path":"a.go","session_id":"s-2","intent_id":"i-2"}],"extra":true}`)
	})
	res, err := c.MergeCheck(context.Background(), testProject, app.MergeCheckRequest{
		HeadRef: testHeadRef, HeadSHA: testHeadSHA, BaseRef: "main", PullRequest: 7,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := app.MergeCheckResult{Conclusion: app.Failure, Summary: "1 problem", SessionID: "s-1",
		Findings: []app.Finding{{Rule: "held", Path: "a.go", SessionID: "s-2", IntentID: "i-2"}}}
	got, _ := json.Marshal(res)
	wantJSON, _ := json.Marshal(want)
	if string(got) != string(wantJSON) {
		t.Fatalf("result = %s, want %s", got, wantJSON)
	}
}

func TestMergeCheckErrorKinds(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
		calls  int32
		detail string
	}{
		{"500", 500, "", app.ErrCoordinatorUnavailable, 3, "status 500"},
		{"503", 503, "", app.ErrCoordinatorUnavailable, 3, "status 503"},
		{"429", 429, "", app.ErrCoordinatorUnavailable, 3, "status 429"},
		{"400", 400, `{"error":{"code":"invalid_argument","message":"files[0] has a .. segment"}}`, app.ErrCoordinatorRefused, 1, "invalid_argument: files[0] has a .. segment"},
		{"403", 403, `{"error":{"code":"forbidden","message":"token lacks checks:read"}}`, app.ErrCoordinatorRefused, 1, "status 403"},
		{"404 no body", 404, "", app.ErrCoordinatorRefused, 1, "status 404"},
		{"200 not json", 200, "<html>", app.ErrCoordinatorBadResponse, 1, ""},
		{"200 neutral", 200, `{"conclusion":"neutral"}`, app.ErrCoordinatorBadResponse, 1, "not success or failure"},
		{"200 empty", 200, `{}`, app.ErrCoordinatorBadResponse, 1, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := newCoordinator(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			_, err := c.MergeCheck(context.Background(), testProject, app.MergeCheckRequest{})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if !strings.Contains(err.Error(), tc.detail) {
				t.Fatalf("err = %q, want %q", err, tc.detail)
			}
			if strings.Contains(err.Error(), testIntegrationToken) {
				t.Fatalf("err holds the token: %q", err)
			}
			if n := calls.Load(); n != tc.calls {
				t.Fatalf("calls = %d, want %d", n, tc.calls)
			}
		})
	}
}

func TestMergeCheckRecoversOnRetry(t *testing.T) {
	var n atomic.Int32
	c, calls := newCoordinator(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"conclusion":"success","summary":"ok","session_id":"","findings":[]}`)
	})
	res, err := c.MergeCheck(context.Background(), testProject, app.MergeCheckRequest{})
	if err != nil || res.Conclusion != app.Success {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestMergeCheckCoordinatorDown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	u, _ := url.Parse(srv.URL)
	srv.Close()
	c := app.NewCoordinatorClient(u, app.NewSecret(testIntegrationToken))
	c.RetryDelays = []time.Duration{time.Millisecond}
	_, err := c.MergeCheck(context.Background(), testProject, app.MergeCheckRequest{})
	if !errors.Is(err, app.ErrCoordinatorUnavailable) {
		t.Fatalf("err = %v, want ErrCoordinatorUnavailable", err)
	}
}

func TestMergeCheckStopsRetryingOnCancel(t *testing.T) {
	c, calls := newCoordinator(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	c.RetryDelays = []time.Duration{time.Hour}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.MergeCheck(ctx, testProject, app.MergeCheckRequest{})
	if !errors.Is(err, app.ErrCoordinatorUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}
