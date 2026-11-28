// SPDX-License-Identifier: Apache-2.0

package secretscan

import (
	"slices"
	"strings"
	"testing"
)

// fake builds a credential-shaped string at run time, so no literal in this
// file looks like a real secret to a repository scanner.
func fake(prefix string, n int) string {
	return prefix + strings.Repeat("Q7", n/2) + strings.Repeat("x", n%2)
}

func TestRedactFindsEachKind(t *testing.T) {
	cases := []struct {
		name, in, kind, kept string
	}{
		{"private key", "key:\n-----BEGIN " + "RSA PRIVATE KEY-----\nMIIabc\n-----END RSA PRIVATE KEY-----\nbye", "private_key", "bye"},
		{"unterminated private key", "-----BEGIN " + "OPENSSH PRIVATE KEY-----\nb3Blbn", "private_key", ""},
		{"zentri session token", "use " + fake("zt_s_", 43), "zentri_token", "use "},
		{"zentri invite", "code " + fake("ztinv_", 24), "zentri_token", "code "},
		{"aws key id", "id AKIA" + strings.Repeat("Z", 16) + " ok", "aws_access_key", " ok"},
		{"github token", fake("ghp_", 36), "github_token", ""},
		{"github fine-grained token", fake("github_pat_", 40), "github_token", ""},
		{"gitlab token", fake("glpat-", 20), "gitlab_token", ""},
		{"slack token", fake("xoxb-", 24), "slack_token", ""},
		{"stripe key", fake("sk_live_", 24), "stripe_key", ""},
		{"google key", fake("AIza", 35), "google_api_key", ""},
		{"model api key", fake("sk-", 40), "api_key", ""},
		{"jwt", "eyJ" + fake("", 12) + "." + fake("", 12) + "." + fake("", 12), "jwt", ""},
		{"url credentials", "postgres://app:" + fake("", 16) + "@db:5432/x", "url_credentials", "postgres://app:"},
		{"bearer", "Authorization: Bearer " + fake("", 32), "bearer", "Authorization: Bearer "},
		{"password assignment", `DB_PASSWORD="` + fake("", 12) + `"`, "assignment", `DB_PASSWORD="`},
		{"api key assignment", "api_key: " + fake("", 20), "assignment", "api_key: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, kinds := Redact(c.in)
			if !slices.Contains(kinds, c.kind) {
				t.Fatalf("Redact(%q) kinds = %v, want %s", c.in, kinds, c.kind)
			}
			if strings.Contains(got, "Q7Q7Q7") || strings.Contains(got, "MIIabc") || strings.Contains(got, "b3Blbn") || strings.Contains(got, "ZZZZ") {
				t.Fatalf("Redact(%q) = %q, the secret survived", c.in, got)
			}
			if !strings.Contains(got, "[REDACTED:"+c.kind+"]") || !strings.Contains(got, c.kept) {
				t.Fatalf("Redact(%q) = %q, want the %s mark and %q kept", c.in, got, c.kind, c.kept)
			}
		})
	}
}

func TestRedactKeepsTheRestOfAURL(t *testing.T) {
	got, _ := Redact("https://bot:" + fake("", 16) + "@git.example.com/repo.git")
	if got != "https://bot:[REDACTED:url_credentials]@git.example.com/repo.git" {
		t.Fatalf("got %q", got)
	}
}

func TestRedactLeavesOrdinaryNotesAlone(t *testing.T) {
	for _, in := range []string{
		"I am rewriting src/auth/token.go; the session token expires after 24 hours.",
		"Please hold off on the password reset form until ENG-302 lands.",
		"secret = TBD, see the vault",
		"See https://example.com/docs and run `make test`.",
		"a token: [REDACTED:github_token]",
	} {
		got, kinds := Redact(in)
		if got != in || kinds != nil {
			t.Errorf("Redact(%q) = %q, %v; want it unchanged", in, got, kinds)
		}
	}
}

func TestRedactReportsKindsSortedOnce(t *testing.T) {
	_, kinds := Redact(fake("sk-", 40) + " " + fake("ghp_", 36) + " " + fake("sk-", 30))
	if !slices.Equal(kinds, []string{"api_key", "github_token"}) {
		t.Fatalf("kinds = %v", kinds)
	}
}
