// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func automergeFix(extra map[string]any) map[string]any {
	s := map[string]any{"enabled": false, "budgets": []any{}, "updated_at": nil, "updated_by": nil}
	for k, v := range extra {
		s[k] = v
	}
	return s
}

func TestAutomergeShow(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/automerge", reply(200, automergeFix(map[string]any{
		"enabled": true, "updated_at": "2026-12-04T10:00:00Z", "updated_by": "lea",
		"budgets": []any{map[string]any{"metric": "bundle_kb", "max": 250}, map[string]any{"metric": "coverage_pct", "min": 80.5}},
	})))
	out, _, err := h.run("automerge", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{" is on.", "2026-12-04 10:00:00 by lea", "bundle_kb                max 250", "coverage_pct             min 80.5"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show lacks %q:\n%s", want, out)
		}
	}
}

func TestAutomergeEnableDisable(t *testing.T) {
	for cmd, want := range map[string]bool{"enable": true, "disable": false} {
		h := newHarness(t)
		h.login()
		h.api.handle("PATCH /v1/projects/{id}/automerge", reply(200, automergeFix(map[string]any{"enabled": want})))
		if _, _, err := h.run("automerge", cmd); err != nil {
			t.Fatal(err)
		}
		calls := h.api.find("PATCH", "/v1/projects/"+projectID+"/automerge")
		if len(calls) != 1 || !reflect.DeepEqual(calls[0].Body, map[string]any{"enabled": want}) {
			t.Fatalf("%s sent %+v", cmd, calls)
		}
	}
}

func TestAutomergeBudgetsFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "zentri.budgets.yml")
	if err := os.WriteFile(path, []byte("budgets:\n  - metric: bundle_kb\n    max: 250\n  - metric: coverage_pct\n    min: 80\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	h.login()
	h.api.handle("PATCH /v1/projects/{id}/automerge", reply(200, automergeFix(nil)))
	if _, _, err := h.run("automerge", "budgets", path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.run("automerge", "budgets", "--clear"); err != nil {
		t.Fatal(err)
	}
	calls := h.api.find("PATCH", "/v1/projects/"+projectID+"/automerge")
	want := map[string]any{"budgets": []any{
		map[string]any{"metric": "bundle_kb", "max": float64(250)},
		map[string]any{"metric": "coverage_pct", "min": float64(80)},
	}}
	if len(calls) != 2 || !reflect.DeepEqual(calls[0].Body, want) || !reflect.DeepEqual(calls[1].Body, map[string]any{"budgets": []any{}}) {
		t.Fatalf("sent %+v", calls)
	}
}

// A file zt cannot read as budgets sends nothing.
func TestAutomergeBudgetsRefusesBadFiles(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"typo":    "budgets:\n  - metric: a\n    maximum: 1\n",
		"no max":  "budgets:\n  - metric: a\n",
		"both":    "budgets:\n  - metric: a\n    max: 1\n    min: 0\n",
		"not yml": "budgets: [",
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".yml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		h := newHarness(t)
		h.login()
		if _, _, err := h.run("automerge", "budgets", path); err == nil || h.api.count() != 0 {
			t.Errorf("%s: err %v, %d calls", name, err, h.api.count())
		}
	}
	h := newHarness(t)
	h.login()
	if _, _, err := h.run("automerge", "budgets", "x.yml", "--clear"); err == nil {
		t.Error("FILE and --clear both accepted")
	}
}
