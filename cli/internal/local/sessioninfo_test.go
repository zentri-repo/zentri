// SPDX-License-Identifier: Apache-2.0

package local

import (
	"os"
	"strings"
	"testing"
)

func TestSessionInfoRoundTripsPrivately(t *testing.T) {
	wt := t.TempDir()
	in := SessionInfo{
		SessionID: "s1", ProjectID: "p1", Server: "https://zentri.example", Agent: "claude",
		BaseCommit: "93ef024", HooksPath: ".githooks", EditsFailOpen: true,
	}
	for range 2 { // writing twice is the same as writing once
		if err := WriteSessionInfo(wt, in); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadSessionInfo(wt)
	if err != nil || got != in {
		t.Fatalf("ReadSessionInfo = %+v, %v; want %+v", got, err, in)
	}
	fi, err := os.Stat(SessionInfoPath(wt))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", fi.Mode(), err)
	}
	b, _ := os.ReadFile(SessionInfoPath(wt))
	if strings.Contains(string(b), "token") {
		t.Fatalf("session.json mentions a token:\n%s", b)
	}
}
