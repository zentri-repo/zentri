// SPDX-License-Identifier: Apache-2.0

package modelclient_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/modelclient"
)

func TestSecretFormatting(t *testing.T) {
	key := testKey()
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		if got := fmt.Sprintf(verb, key); got != "[REDACTED]" {
			t.Errorf("Sprintf(%s) = %q, want [REDACTED]", verb, got)
		}
	}
	if key.String() != "[REDACTED]" || key.GoString() != "[REDACTED]" {
		t.Errorf("String/GoString = %q/%q", key.String(), key.GoString())
	}

	cfg := modelclient.LLMConfig{BaseURL: "http://models.internal/v1", Model: "m", APIKey: key}
	var outputs []string
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		outputs = append(outputs, fmt.Sprintf(verb, cfg), fmt.Sprintf(verb, &cfg))
	}
	asJSON, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(asJSON), `"APIKey":"[REDACTED]"`) {
		t.Errorf("json = %s", asJSON)
	}
	text, err := key.MarshalText()
	if err != nil || string(text) != "[REDACTED]" {
		t.Errorf("MarshalText = %q, %v", text, err)
	}
	var logs bytes.Buffer
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("config", "key", key, "cfg", cfg)
	slog.New(slog.NewTextHandler(&logs, nil)).Info("config", "key", key, "cfg", cfg)
	outputs = append(outputs, string(asJSON), logs.String())
	for _, out := range outputs {
		if strings.Contains(out, key.Reveal()) || !strings.Contains(out, "[REDACTED]") {
			t.Errorf("output does not redact the key: %s", out)
		}
	}

	if key.Reveal() != "sk-"+"test-not-a-real-key" || key.Empty() {
		t.Error("Reveal or Empty lost the value")
	}
	if !(modelclient.Secret{}).Empty() || !modelclient.NewSecret("").Empty() {
		t.Error("zero Secret is not Empty")
	}
}

func TestReadSecretFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	key := testKey().Reveal()

	got, err := modelclient.ReadSecretFile(write("trimmed", "  "+key+"\r\n\n"))
	if err != nil || got.Reveal() != key {
		t.Fatalf("trimmed: got %q, %v", got.Reveal(), err)
	}
	atLimit := key + strings.Repeat("\n", 8<<10-len(key))
	if got, err := modelclient.ReadSecretFile(write("at-limit", atLimit)); err != nil || got.Reveal() != key {
		t.Fatalf("8 KiB file: got %q, %v", got.Reveal(), err)
	}

	for name, content := range map[string]string{
		"empty":         "",
		"blank":         " \n\t\n",
		"over 8 KiB":    key + strings.Repeat("x", 8<<10+1-len(key)),
		"inner newline": key + "\n" + key,
		"control char":  key + "\x00tail",
	} {
		_, err := modelclient.ReadSecretFile(write(strings.ReplaceAll(name, " ", "-"), content))
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if strings.TrimSpace(content) != "" && strings.Contains(err.Error(), key) {
			t.Errorf("%s: error leaks the content: %v", name, err)
		}
	}
	if _, err := modelclient.ReadSecretFile(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing file: no error")
	}
}
