// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"zentri.dev/zentri/integrations/github-check/app"
)

func TestParseRepoMap(t *testing.T) {
	m, err := app.ParseRepoMap([]byte(`{"repositories":{
		"Acme/API": "0B5C4F3E-8D0A-4B8E-9A43-2F1F1F6F6C11",
		"acme/web.site": "1c6d5a4f-9e1b-4c9f-8b54-3a2a2a7a7d22"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Len() != 2 {
		t.Fatalf("len = %d", m.Len())
	}
	if p, ok := m.Project(app.Repo{Owner: "acme", Name: "api"}); !ok || p != testProject {
		t.Fatalf("project = %q %v, want the canonical UUID", p, ok)
	}
	if _, ok := m.Project(app.Repo{Owner: "acme", Name: "other"}); ok {
		t.Fatal("unmapped repository found")
	}
}

func TestParseRepoMapRefuses(t *testing.T) {
	cases := map[string]string{
		"not json":      `repositories: {}`,
		"empty":         `{"repositories":{}}`,
		"no key":        `{}`,
		"unknown field": `{"repositories":{"a/b":"` + testProject + `"},"x":1}`,
		"two values":    `{"repositories":{"a/b":"` + testProject + `"}} {}`,
		"bad repo":      `{"repositories":{"a":"` + testProject + `"}}`,
		"bad uuid":      `{"repositories":{"a/b":"not-a-uuid"}}`,
		"braced uuid":   `{"repositories":{"a/b":"{` + testProject + `}"}}`,
		"case dup":      `{"repositories":{"a/b":"` + testProject + `","A/B":"` + testProject + `"}}`,
		"number value":  `{"repositories":{"a/b":1}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := app.ParseRepoMap([]byte(raw)); err == nil {
				t.Fatal("err = nil")
			}
		})
	}
}

func TestParseRepo(t *testing.T) {
	good := []string{"acme/api", "a/b", "my-org/my.repo_1", "A1/.github"}
	bad := []string{"", "acme", "/api", "acme/", "-acme/api", "acme/..", "acme/.", "ac me/api", "acme/a/b",
		"acme/" + strings.Repeat("a", 101), "acme/ap%69", "acme/api\n"}
	for _, s := range good {
		if _, err := app.ParseRepo(s); err != nil {
			t.Errorf("ParseRepo(%q) = %v", s, err)
		}
	}
	for _, s := range bad {
		if _, err := app.ParseRepo(s); err == nil {
			t.Errorf("ParseRepo(%q) = nil error", s)
		}
	}
}

func TestSecretRedacts(t *testing.T) {
	s := app.NewSecret("hunter2-SENTINEL")
	var logs lockedBuffer
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("x", "secret", s)
	j, _ := json.Marshal(struct{ S app.Secret }{s})
	for _, out := range []string{
		fmt.Sprint(s), fmt.Sprintf("%s %v %+v %#v %q %x %d", s, s, s, s, s, s, s), s.String(), string(j), logs.String(),
	} {
		if strings.Contains(out, "SENTINEL") || !strings.Contains(out, "[REDACTED]") {
			t.Fatalf("output = %q", out)
		}
	}
	if s.Reveal() != "hunter2-SENTINEL" {
		t.Fatal("Reveal lost the value")
	}
}
