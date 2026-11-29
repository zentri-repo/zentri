// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

// marker writes a marker that the test's own uid owns.
func marker(t *testing.T, text string, mode os.FileMode) Marker {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "zentri")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "sandbox")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return Marker{Path: p, Owner: os.Getuid()}
}

func TestDetect(t *testing.T) {
	m := marker(t, MarkerText, 0o644)
	if ok, err := m.Detect(); !ok || err != nil {
		t.Fatalf("Detect() = %v, %v; want true", ok, err)
	}
}

func TestDetectNoMarker(t *testing.T) {
	for _, m := range []Marker{{}, {Path: filepath.Join(t.TempDir(), "absent"), Owner: os.Getuid()}} {
		if ok, err := m.Detect(); ok || err != nil {
			t.Errorf("Detect(%q) = %v, %v; want false and no error", m.Path, ok, err)
		}
	}
}

func TestDetectRefusesUntrustedMarker(t *testing.T) {
	cases := map[string]func(t *testing.T) Marker{
		"other owner": func(t *testing.T) Marker {
			m := marker(t, MarkerText, 0o644)
			m.Owner = os.Getuid() + 1
			return m
		},
		"group writable": func(t *testing.T) Marker { return marker(t, MarkerText, 0o664) },
		"world writable": func(t *testing.T) Marker { return marker(t, MarkerText, 0o646) },
		"other content":  func(t *testing.T) Marker { return marker(t, "sandbox\n", 0o644) },
		"longer content": func(t *testing.T) Marker { return marker(t, MarkerText+"x", 0o644) },
		"writable dir": func(t *testing.T) Marker {
			m := marker(t, MarkerText, 0o644)
			if err := os.Chmod(filepath.Dir(m.Path), 0o777); err != nil {
				t.Fatal(err)
			}
			return m
		},
		"symlink": func(t *testing.T) Marker {
			genuine := marker(t, MarkerText, 0o644)
			p := filepath.Join(filepath.Dir(genuine.Path), "link")
			if err := os.Symlink(genuine.Path, p); err != nil {
				t.Fatal(err)
			}
			return Marker{Path: p, Owner: os.Getuid()}
		},
		"directory": func(t *testing.T) Marker {
			m := marker(t, MarkerText, 0o644)
			p := filepath.Join(filepath.Dir(m.Path), "dir")
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
			return Marker{Path: p, Owner: os.Getuid()}
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			if ok, err := mk(t).Detect(); ok || err == nil {
				t.Fatalf("Detect() = %v, %v; want an error", ok, err)
			}
		})
	}
}
