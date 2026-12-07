// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/kb"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/plans"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/sessions"
)

// connect serves the tools in memory. The services are nil, so only calls
// the SDK refuses before a tool runs are safe.
func connect(t *testing.T) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	h := NewHandler(Deps{})
	ct, st := sdk.NewInMemoryTransports()
	ss, err := h.server(auth.Principal{}).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "v0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestToolActionsAreInTheAuthorizationTable(t *testing.T) {
	known := auth.Actions()
	for _, tl := range tools {
		if len(tl.actions) == 0 {
			t.Errorf("%s names no action", tl.def.Name)
		}
		for _, a := range tl.actions {
			if !slices.Contains(known, a) {
				t.Errorf("%s names %s, which authorize() does not know", tl.def.Name, a)
			}
		}
	}
}

func TestInstructionsFitCodexAndSayTheRules(t *testing.T) {
	if n := len(Instructions); n >= 512 {
		t.Fatalf("instructions are %d bytes, want under 512", n)
	}
	for _, want := range []string{"Hooks claim", "another session holds the file", "do not write it another way",
		"end of tool results", "zentri_check_inbox", "zentri_claim_file", "zentri_ask", "zentri_propose_decision",
		"If your agent has the zentri-prd and zentri-adr skills"} {
		if !strings.Contains(Instructions, want) {
			t.Errorf("instructions do not say %q", want)
		}
	}
	if got := connect(t).InitializeResult().Instructions; got != Instructions {
		t.Errorf("initialize sent instructions %q", got)
	}
}

// TestToolsList checks the served list, and logs its size because every
// session pays for it in context (ADR-0007 consequences).
func TestToolsList(t *testing.T) {
	res, err := connect(t).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
		a := tl.Annotations
		if a == nil || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: openWorldHint is not false", tl.Name)
		}
		if !a.ReadOnlyHint && (a.DestructiveHint == nil || *a.DestructiveHint) {
			t.Errorf("%s: a write tool must say it is not destructive", tl.Name)
		}
		var schema struct {
			Type                 string `json:"type"`
			AdditionalProperties *bool  `json:"additionalProperties"`
		}
		b, _ := json.Marshal(tl.InputSchema)
		if err := json.Unmarshal(b, &schema); err != nil || schema.Type != "object" ||
			schema.AdditionalProperties == nil || *schema.AdditionalProperties {
			t.Errorf("%s: input schema %s is not a closed object", tl.Name, b)
		}
		// go-sdk v1.8.0 panics, outside any handler, when it applies a
		// default to "arguments": null. That would crash the coordinator.
		if strings.Contains(string(b), `"default"`) {
			t.Errorf("%s: input schema %s sets a default", tl.Name, b)
		}
	}
	slices.Sort(names)
	want := []string{"zentri_ask", "zentri_check_inbox", "zentri_claim_file", "zentri_context", "zentri_get_session_diff",
		"zentri_heartbeat", "zentri_list_active_sessions", "zentri_post_note", "zentri_propose_decision",
		"zentri_release_file", "zentri_search_context", "zentri_search_decisions", "zentri_submit_plan", "zentri_update_prd"}
	if !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}

	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tools/list result: %d bytes", len(b))
	// Nine tools took 4.8 KiB. The four of ADR-0009 add about 2.9 KiB, and
	// zentri_search_context of ADR-0024 about 0.7 KiB.
	if len(b) > 9<<10 {
		t.Errorf("tools/list result is %d bytes, over the 9 KiB budget", len(b))
	}
}

func TestSchemasRefuseBadArguments(t *testing.T) {
	cs := connect(t)
	many := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("f%d.go", i)
		}
		return out
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"zentri_claim_file", map[string]any{}},
		{"zentri_claim_file", map[string]any{"paths": []string{}}},
		{"zentri_claim_file", map[string]any{"paths": many(maxClaimPaths + 1)}},
		{"zentri_claim_file", map[string]any{"paths": []string{""}}},
		{"zentri_claim_file", map[string]any{"paths": []string{"a.go"}, "session_id": uuid.NewString()}},
		{"zentri_release_file", map[string]any{"paths": many(maxReleasePaths + 1)}},
		{"zentri_heartbeat", map[string]any{"activity": strings.Repeat("é", sessions.MaxActivity+1)}},
		{"zentri_check_inbox", map[string]any{"limit": 0}},
		{"zentri_check_inbox", map[string]any{"limit": maxInbox + 1}},
		{"zentri_post_note", map[string]any{"paths": []string{"a.go"}}},
		{"zentri_post_note", map[string]any{"text": ""}},
		{"zentri_context", map[string]any{"session_id": uuid.NewString()}},
		{"zentri_ask", map[string]any{"text": "Which?", "kind": "legal"}},
		{"zentri_ask", map[string]any{"text": strings.Repeat("q", questions.MaxTextBytes+1), "kind": "product"}},
		{"zentri_ask", map[string]any{"text": "Which?", "kind": "product", "options": many(questions.MaxOptions + 1)}},
		{"zentri_ask", map[string]any{"question_id": "not-a-uuid"}},
		{"zentri_search_decisions", map[string]any{"limit": maxSearchResults + 1}},
		{"zentri_search_decisions", map[string]any{"status": []string{"maybe"}}},
		{"zentri_search_context", map[string]any{}},
		{"zentri_search_context", map[string]any{"query": ""}},
		{"zentri_search_context", map[string]any{"query": "q", "kinds": []string{"chat"}}},
		{"zentri_search_context", map[string]any{"query": "q", "limit": maxSearchResults + 1}},
		{"zentri_search_context", map[string]any{"query": strings.Repeat("q", kb.MaxQueryBytes+1)}},
		{"zentri_propose_decision", map[string]any{"title": "T", "context": "C", "decision": "D"}},
		{"zentri_propose_decision", map[string]any{"title": "T", "context": "C", "decision": "D", "consequences": "E", "risk": "medium"}},
		{"zentri_update_prd", map[string]any{"title": "T", "body": "B"}},
		{"zentri_update_prd", map[string]any{"title": "T", "body": "B", "base_revision": -1}},
	} {
		res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if err != nil {
			t.Fatalf("%s %v: %v", tc.tool, tc.args, err)
		}
		if !res.IsError {
			t.Errorf("%s accepted %v", tc.tool, tc.args)
		}
	}
}

func TestContentKeepsTheDigestWhole(t *testing.T) {
	digest := "Zentri notices: " + strings.Repeat("d", 300)
	text := strings.Repeat("é", MaxResultBytes)
	got := content(text, digest)
	if len(got) != 2 {
		t.Fatalf("got %d blocks, want text and digest", len(got))
	}
	first, second := got[0].(*sdk.TextContent).Text, got[1].(*sdk.TextContent).Text
	if second != digest {
		t.Errorf("digest changed to %q", second)
	}
	if n := len(first) + len(second); n > MaxResultBytes {
		t.Errorf("result is %d bytes, over %d", n, MaxResultBytes)
	}
	if !utf8.ValidString(first) || !strings.Contains(first, "[truncated from") {
		t.Errorf("text was not cut cleanly: %q", first[len(first)-40:])
	}

	if got := content("ok", ""); len(got) != 1 || got[0].(*sdk.TextContent).Text != "ok" {
		t.Errorf("content without a digest = %v", got)
	}
}

func TestContextFitsAndCounts(t *testing.T) {
	activity := strings.Repeat("a", sessions.MaxActivity)
	s := sessions.Session{ID: uuid.New(), Status: domain.SessionRunning, Activity: &activity}
	var held []claims.Claim
	for i := range 500 {
		held = append(held, claims.Claim{Path: fmt.Sprintf("%s/%03d.go", strings.Repeat("dir/", 200), i)})
	}
	var others []sessions.Summary
	for range 30 {
		others = append(others, sessions.Summary{ID: uuid.New(), UserHandle: "bob", Status: domain.SessionRunning, Activity: &activity})
	}
	intent := strings.Repeat("ü", claims.MaxIntentSummary)
	var files []string
	for i := range 200 {
		files = append(files, fmt.Sprintf("%s/%03d.go", strings.Repeat("pkg/", 100), i))
	}
	plan := &plans.Plan{Summary: strings.Repeat("€", plans.MaxSummaryBytes/3), Steps: []string{"one", "two"}, Files: files}

	got := renderContext(s, intent, plan, held, others)
	if len(got) > MaxContextBytes {
		t.Errorf("context is %d bytes, over %d", len(got), MaxContextBytes)
	}
	for _, want := range []string{s.ID.String(), "Intent: " + intent, "(2 steps).", "Plan files: 200.",
		"You hold 500 claim(s)", "Other active sessions: 30.", "And 20 more.", contextRules} {
		if !strings.Contains(got, want) {
			t.Errorf("context does not contain %q:\n%s", want, got)
		}
	}

	small := renderContext(s, "", &plans.Plan{Summary: "Add a route", Files: []string{"api/", "x.go"}},
		[]claims.Claim{{Path: "a.go"}, {Path: "b.go"}}, nil)
	for _, want := range []string{"Plan: Add a route (0 steps).", "Plan files: 2: api/, x.go.",
		"You hold 2 claim(s): a.go, b.go.", "Other active sessions: 0."} {
		if !strings.Contains(small, want) {
			t.Errorf("context does not contain %q:\n%s", want, small)
		}
	}
	if strings.Contains(small, "Intent:") {
		t.Errorf("context shows an intent the session does not have:\n%s", small)
	}
	if bare := renderContext(s, "", nil, nil, nil); strings.Contains(bare, "Plan") {
		t.Errorf("context shows a plan the session does not have:\n%s", bare)
	}
}

func TestTruncateCutsOnARuneBoundary(t *testing.T) {
	for limit := 30; limit < 60; limit++ {
		got := truncate(strings.Repeat("€", 40), limit)
		if len(got) > limit || !utf8.ValidString(got) {
			t.Errorf("truncate(_, %d) = %q (%d bytes)", limit, got, len(got))
		}
	}
	if got := truncate("short", 10); got != "short" {
		t.Errorf("truncate kept %q, want the text unchanged", got)
	}
}

func TestDiffFitsAndSaysWhatWasCut(t *testing.T) {
	id, base, at := uuid.New(), strings.Repeat("a", 40), time.Now()
	var numstat []plans.NumstatEntry
	for i := range plans.MaxNumstat {
		numstat = append(numstat, plans.NumstatEntry{Path: fmt.Sprintf("dir/%04d.go", i), Added: 3, Deleted: 1})
	}
	var syms []symbols.Symbol
	for i := range 1000 {
		syms = append(syms, symbols.Symbol{Kind: symbols.Func, Name: fmt.Sprintf("F%d", i), Path: "a.go",
			Signature: strings.Repeat("s", 200)})
	}
	next := plans.MaxDiffSlice
	d := plans.Diff{SessionID: uuid.New(), SnapshotID: &id, BaseCommit: &base, CreatedAt: &at, Numstat: numstat,
		Symbols: syms, Patch: strings.Repeat("+x\n", plans.MaxDiffSlice/3), NextOffset: &next, PatchBytes: 3 * plans.MaxDiffSlice}

	got := renderDiff(d, MaxResultBytes-digestReserve)
	if len(got) > MaxResultBytes-digestReserve {
		t.Errorf("diff is %d bytes, over %d", len(got), MaxResultBytes-digestReserve)
	}
	for _, want := range []string{base, "of 5000 (more: true):", "of 1000 (more: true):",
		fmt.Sprintf("Patch bytes 0 to %d of %d. Next offset %d.", len(d.Patch), d.PatchBytes, next), d.Patch} {
		if !strings.Contains(got, want) {
			t.Errorf("diff does not contain %q", oneline.Truncate(want, 80))
		}
	}

	d.Numstat, d.Symbols = []plans.NumstatEntry{{Path: "img.png", Binary: true}, {Path: "a.go", Added: 2}}, syms[:1]
	d.Patch, d.NextOffset, d.PatchBytes, d.PatchTruncated = "diff --git a/a.go b/a.go\n", nil, 25, true
	small := renderDiff(d, MaxResultBytes-digestReserve)
	for _, want := range []string{"Files 2 of 2 (more: false):\nbin img.png\n+2 -0 a.go", "Symbols 1 of 1 (more: false):\nfunc F0 a.go: sss",
		"This is the last slice. The sender cut the patch to fit."} {
		if !strings.Contains(small, want) {
			t.Errorf("diff does not contain %q:\n%s", want, small)
		}
	}
	if none := renderDiff(plans.Diff{SessionID: d.SessionID}, 100); !strings.Contains(none, "no snapshot") {
		t.Errorf("diff of a session with no snapshot = %q", none)
	}
}
