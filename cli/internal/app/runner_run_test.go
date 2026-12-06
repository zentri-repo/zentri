// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadRunnerToken(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if tok, err := readRunnerToken(write("ok", "zt_r_abc\n", 0o600)); err != nil || tok != "zt_r_abc" {
		t.Fatalf("readRunnerToken = %q, %v", tok, err)
	}
	for name, p := range map[string]string{
		"group readable": write("open", "zt_r_abc\n", 0o640),
		"user token":     write("user", "zt_u_abc\n", 0o600),
		"two tokens":     write("two", "zt_r_a zt_r_b\n", 0o600),
		"missing":        filepath.Join(dir, "none"),
	} {
		_, err := readRunnerToken(p)
		if err == nil {
			t.Errorf("%s: took it", name)
		} else if strings.Contains(err.Error(), "zt_r_a") || strings.Contains(err.Error(), "abc") {
			t.Errorf("%s: the error carries the token: %v", name, err)
		}
	}
}
