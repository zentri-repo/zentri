// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"errors"
	"strings"
	"testing"

	"zentri.dev/zentri/integrations/github-check/app"
)

// GitHub's published test vector for X-Hub-Signature-256.
func TestVerifySignatureGitHubVector(t *testing.T) {
	const want = "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17"
	if got := sign("It's a Secret to Everybody", []byte("Hello, World!")); got != want {
		t.Fatalf("sign = %s, want %s", got, want)
	}
	if err := app.VerifySignature([]byte("It's a Secret to Everybody"), []byte("Hello, World!"), want); err != nil {
		t.Fatalf("VerifySignature = %v, want nil", err)
	}
}

func TestVerifySignatureRefuses(t *testing.T) {
	secret := []byte("It's a Secret to Everybody")
	body := []byte("Hello, World!")
	good := sign(string(secret), body)
	digits := strings.TrimPrefix(good, "sha256=")
	cases := []struct {
		name, header string
		want         error
	}{
		{"missing", "", app.ErrSignatureMissing},
		{"sha1", "sha1=" + digits[:40], app.ErrSignatureMalformed},
		{"no prefix", digits, app.ErrSignatureMalformed},
		{"wrong algorithm name", "sha512=" + digits, app.ErrSignatureMalformed},
		{"short", "sha256=" + digits[:63], app.ErrSignatureMalformed},
		{"long", good + "0", app.ErrSignatureMalformed},
		{"not hex", "sha256=" + strings.Repeat("z", 64), app.ErrSignatureMalformed},
		{"space", " " + good, app.ErrSignatureMalformed},
		{"one bit off", good[:len(good)-1] + flip(good[len(good)-1]), app.ErrSignatureMismatch},
		{"wrong secret", sign("another secret", body), app.ErrSignatureMismatch},
		{"other body", sign(string(secret), []byte("Hello, World?")), app.ErrSignatureMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := app.VerifySignature(secret, body, tc.header); !errors.Is(err, tc.want) {
				t.Fatalf("VerifySignature = %v, want %v", err, tc.want)
			}
		})
	}
}

func flip(c byte) string {
	if c == '0' {
		return "1"
	}
	return "0"
}
