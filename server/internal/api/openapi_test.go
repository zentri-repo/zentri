// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"zentri.dev/zentri/server/internal/auth"
)

func loadSpec(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromData(Spec)
	if err != nil {
		t.Fatalf("load openapi.yaml: %v", err)
	}
	return doc
}

func TestSpecIsValidOpenAPI31(t *testing.T) {
	doc := loadSpec(t)
	if doc.OpenAPI != "3.1.0" || !doc.IsOpenAPI31OrLater() {
		t.Fatalf("openapi = %q, want 3.1.0", doc.OpenAPI)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("openapi.yaml is not valid: %v", err)
	}
}

// TestSpecMatchesRoutes fails when a route is missing from the spec, the spec
// documents a route the server does not serve, or the two disagree on the
// operation ID or on whether a token is required.
func TestSpecMatchesRoutes(t *testing.T) {
	doc := loadSpec(t)
	served := map[string]Route{}
	for _, rt := range Routes() {
		key := rt.Method + " " + rt.Pattern
		if _, dup := served[key]; dup {
			t.Errorf("route %s is in the table twice", key)
		}
		served[key] = rt
	}

	documented := map[string]bool{}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			key := method + " " + path
			documented[key] = true
			rt, ok := served[key]
			if !ok {
				t.Errorf("openapi.yaml documents %s, which the server does not serve", key)
				continue
			}
			if op.OperationID != rt.OperationID {
				t.Errorf("%s: operationId %q in openapi.yaml, %q in routes.go", key, op.OperationID, rt.OperationID)
			}
			public := op.Security != nil && len(*op.Security) == 0
			if public != (rt.Action == "") {
				t.Errorf("%s: openapi.yaml public=%v, routes.go public=%v", key, public, rt.Action == "")
			}
			if rt.Action != "" && op.Responses.Value("401") == nil {
				t.Errorf("%s: takes a token but documents no 401", key)
			}
			if strings.HasPrefix(path, "/v1/") && op.Responses.Value("429") == nil {
				t.Errorf("%s: is rate limited but documents no 429", key)
			}
		}
	}
	for key := range served {
		if !documented[key] {
			t.Errorf("routes.go serves %s, which openapi.yaml does not document", key)
		}
	}
}

// TestEveryActionHasOneRoute ties the route table to the authorize() table:
// every route action has rules, and every rule set guards a route.
func TestEveryActionHasOneRoute(t *testing.T) {
	actions := auth.Actions()
	used := map[auth.Action]int{}
	for _, rt := range Routes() {
		if rt.Action == "" {
			continue
		}
		used[rt.Action]++
		if !slices.Contains(actions, rt.Action) {
			t.Errorf("%s %s uses action %q, which authorize() has no rules for", rt.Method, rt.Pattern, rt.Action)
		}
	}
	for _, a := range actions {
		if used[a] != 1 {
			t.Errorf("action %q guards %d routes, want 1", a, used[a])
		}
	}
}

// secretField matches property names that would carry third-party
// credentials or raw secrets. Threat T17: the API never accepts or returns
// them. Zentri's own one-time bearer tokens are named "token" and "code".
var secretField = regexp.MustCompile(`(?i)(oauth|session_?key|api_?key|password|passwd|secret|refresh_token|access_token|private_key|cookie|credential)`)

func TestSpecHasNoCredentialFields(t *testing.T) {
	doc := loadSpec(t)
	err := doc.WalkSchemas(func(ptr string, s *openapi3.SchemaRef) error {
		for name := range s.Value.Properties {
			if secretField.MatchString(name) {
				t.Errorf("%s has property %q, which looks like a credential (T17)", ptr, name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"api_key", "oauth_token", "sessionKey", "refresh_token", "client_secret"} {
		if !secretField.MatchString(p) {
			t.Errorf("the T17 pattern misses %q", p)
		}
	}
}
