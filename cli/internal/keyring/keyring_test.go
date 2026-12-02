// SPDX-License-Identifier: Apache-2.0

package keyring

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	gokeyring "github.com/zalando/go-keyring"
)

// realKeychain names the variable that lets a test write to this machine's
// OS keychain. CI never sets it.
const realKeychain = "ZENTRI_TEST_REAL_KEYCHAIN"

func TestACallWithNoAnswerTimesOut(t *testing.T) {
	// A bus address gets the call past the D-Bus check on Linux.
	bus := func(string) string { return "unix:path=/nonexistent" }
	s := system{getenv: bus, timeout: 10 * time.Millisecond}
	block := make(chan struct{})
	defer close(block)
	start := time.Now()
	_, err := run(s, func() (string, error) { <-block; return "", nil })
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("a call with no answer held zt for %s", d)
	}
}

func TestKeychainErrorsNeverCarryAToken(t *testing.T) {
	tok := "zt_u_" + strings.Repeat("a", 43)
	err := clean(errors.New("add-generic-password -w " + tok + ": failed"))
	if strings.Contains(err.Error(), tok) {
		t.Fatalf("error carries the token: %v", err)
	}
	if !errors.Is(clean(gokeyring.ErrNotFound), ErrNotFound) {
		t.Fatal("the library's not-found is not ErrNotFound")
	}
	if !errors.Is(clean(gokeyring.ErrUnsupportedPlatform), ErrUnavailable) {
		t.Fatal("an unsupported platform is not ErrUnavailable")
	}
}

func TestMemoryKeepsEntriesApart(t *testing.T) {
	var m Memory
	if err := m.Set("zentri", "ana@https://a", "one"); err != nil {
		t.Fatal(err)
	}
	if err := m.Set("zentri", "ben@https://a", "two"); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Get("zentri", "ana@https://a"); err != nil || got != "one" {
		t.Fatalf("Get = %q, %v", got, err)
	}
	if err := m.Delete("zentri", "ana@https://a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get("zentri", "ana@https://a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := m.Delete("zentri", "ana@https://a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete = %v, want ErrNotFound", err)
	}
	if m.Len() != 1 {
		t.Fatalf("Len = %d, want 1", m.Len())
	}
}

// TestRealKeychainRoundTrip writes, reads and deletes one entry in this
// machine's OS keychain. It runs only with ZENTRI_TEST_REAL_KEYCHAIN=1.
func TestRealKeychainRoundTrip(t *testing.T) {
	if os.Getenv(realKeychain) != "1" {
		t.Skip("set " + realKeychain + "=1 to write to this machine's OS keychain")
	}
	k := System(os.Getenv)
	const service, account = "zentri-test", "roundtrip@https://zentri.invalid"
	secret := "zt_u_" + strings.Repeat("t", 43)
	t.Cleanup(func() { _ = k.Delete(service, account) })
	if err := k.Set(service, account, secret); err != nil {
		t.Fatal(err)
	}
	if got, err := k.Get(service, account); err != nil || got != secret {
		t.Fatalf("Get gave a different secret, or %v", err)
	}
	if err := k.Delete(service, account); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Get(service, account); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
}
