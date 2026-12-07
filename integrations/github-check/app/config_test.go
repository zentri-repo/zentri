// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/integrations/github-check/app"
)

const (
	configSecret = "cfg-webhook-secret-SENTINEL-7d1"
	configToken  = "zt_i_SENTINELtoken42"
)

type configFiles struct {
	dir                      string
	key, secret, token, repo string
}

func newConfigFiles(t *testing.T) configFiles {
	t.Helper()
	dir := t.TempDir()
	return configFiles{
		dir:    dir,
		key:    writeFile(t, dir, "app.pem", string(keyPEM(t)), 0o600),
		secret: writeFile(t, dir, "webhook.secret", configSecret+"\n", 0o600),
		token:  writeFile(t, dir, "integration.token", configToken+"\n", 0o640),
		repo:   writeFile(t, dir, "repos.json", `{"repositories":{"acme/api":"`+testProject+`"}}`, 0o644),
	}
}

func (c configFiles) env() map[string]string {
	return map[string]string{
		app.EnvAppID:                "12345",
		app.EnvPrivateKeyFile:       c.key,
		app.EnvWebhookSecretFile:    c.secret,
		app.EnvServer:               "https://zentri.example.com/",
		app.EnvIntegrationTokenFile: c.token,
		app.EnvRepoMapFile:          c.repo,
	}
}

func load(env map[string]string, args ...string) (app.Config, error) {
	return app.LoadConfig(args, func(k string) string { return env[k] }, io.Discard)
}

func TestLoadConfig(t *testing.T) {
	files := newConfigFiles(t)
	cfg, err := load(files.env())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != app.DefaultAddr || cfg.AppID != 12345 || cfg.PrivateKey == nil {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.WebhookSecret.Reveal() != configSecret || cfg.IntegrationToken.Reveal() != configToken {
		t.Fatal("secrets were not read and trimmed")
	}
	if cfg.GitHubAPIURL.String() != app.DefaultGitHubAPIURL || cfg.ServerURL.String() != "https://zentri.example.com" {
		t.Fatalf("urls = %s %s", cfg.GitHubAPIURL, cfg.ServerURL)
	}
	if p, ok := cfg.Repos.Project(app.Repo{Owner: "acme", Name: "api"}); !ok || p != testProject {
		t.Fatalf("repo map = %v %v", p, ok)
	}
	// Without a runs:pr token the App opens no pull requests.
	if cfg.PRToken.Reveal() != "" || cfg.PollInterval != app.DefaultPollInterval {
		t.Fatalf("opener settings = %q %s", cfg.PRToken.Reveal(), cfg.PollInterval)
	}
	if cfg.AutomergeCheck {
		t.Fatal("the auto-merge check is on by default")
	}
}

func TestLoadConfigAutomergeCheck(t *testing.T) {
	files := newConfigFiles(t)
	env := files.env()
	env[app.EnvAutomergeCheck] = "true"
	if cfg, err := load(env); err != nil || !cfg.AutomergeCheck {
		t.Fatalf("env: cfg.AutomergeCheck = %v, err %v", cfg.AutomergeCheck, err)
	}
	if cfg, err := load(env, "-automerge-check", "false"); err != nil || cfg.AutomergeCheck {
		t.Fatalf("flag: cfg.AutomergeCheck = %v, err %v", cfg.AutomergeCheck, err)
	}
}

func TestLoadConfigOpener(t *testing.T) {
	files := newConfigFiles(t)
	env := files.env()
	env[app.EnvPRTokenFile] = writeFile(t, files.dir, "pr.token", "zt_i_PullRequests01\n", 0o600)
	cfg, err := load(env, "-poll-interval", "45s")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PRToken.Reveal() != "zt_i_PullRequests01" || cfg.PollInterval != 45*time.Second {
		t.Fatalf("opener settings = %s", cfg.PollInterval)
	}
}

func TestLoadConfigFlagsWin(t *testing.T) {
	files := newConfigFiles(t)
	cfg, err := load(files.env(), "-addr", ":9000", "-server", "http://127.0.0.1:8080", "-app-id", "7",
		"-github-api-url", "https://ghe.example.com/api/v3/")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":9000" || cfg.ServerURL.String() != "http://127.0.0.1:8080" || cfg.AppID != 7 ||
		cfg.GitHubAPIURL.String() != "https://ghe.example.com/api/v3" {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestLoadConfigVersion(t *testing.T) {
	if _, err := load(nil, "-version"); !errors.Is(err, app.ErrVersion) {
		t.Fatalf("err = %v, want ErrVersion", err)
	}
}

func TestLoadConfigMissingSettings(t *testing.T) {
	_, err := load(nil)
	if err == nil {
		t.Fatal("err = nil")
	}
	for _, env := range []string{app.EnvAppID, app.EnvPrivateKeyFile, app.EnvWebhookSecretFile, app.EnvServer,
		app.EnvIntegrationTokenFile, app.EnvRepoMapFile} {
		if !strings.Contains(err.Error(), env) {
			t.Errorf("err does not name %s: %v", env, err)
		}
	}
}

func TestLoadConfigRefuses(t *testing.T) {
	files := newConfigFiles(t)
	smallKey, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ecKey := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: []byte{0x30, 0x00}}))
	cases := map[string]struct {
		env  map[string]string
		want string
	}{
		"key world readable":    {map[string]string{app.EnvPrivateKeyFile: writeFile(t, files.dir, "k1.pem", string(keyPEM(t)), 0o644)}, "chmod 600"},
		"secret world readable": {map[string]string{app.EnvWebhookSecretFile: writeFile(t, files.dir, "s1", configSecret, 0o604)}, "chmod 600"},
		"token world writable":  {map[string]string{app.EnvIntegrationTokenFile: writeFile(t, files.dir, "t1", configToken, 0o602)}, "chmod 600"},
		"secret missing file":   {map[string]string{app.EnvWebhookSecretFile: filepath.Join(files.dir, "nope")}, "no such file"},
		"secret is a directory": {map[string]string{app.EnvWebhookSecretFile: files.dir}, "not a regular file"},
		"secret empty":          {map[string]string{app.EnvWebhookSecretFile: writeFile(t, files.dir, "s2", "\n", 0o600)}, "empty"},
		"secret short":          {map[string]string{app.EnvWebhookSecretFile: writeFile(t, files.dir, "s3", "short", 0o600)}, "under 16 bytes"},
		"secret control":        {map[string]string{app.EnvWebhookSecretFile: writeFile(t, files.dir, "s4", configSecret+"\x00x", 0o600)}, "control character"},
		"token wrong kind":      {map[string]string{app.EnvIntegrationTokenFile: writeFile(t, files.dir, "t2", "zt_s_SENTINELsession", 0o600)}, "not a zt_i_"},
		"token github":          {map[string]string{app.EnvIntegrationTokenFile: writeFile(t, files.dir, "t3", "ghp_SENTINELgithub", 0o600)}, "not a zt_i_"},
		"key not pem":           {map[string]string{app.EnvPrivateKeyFile: writeFile(t, files.dir, "k2.pem", "SENTINEL", 0o600)}, "not PEM"},
		"key small": {map[string]string{app.EnvPrivateKeyFile: writeFile(t, files.dir, "k3.pem", string(pem.EncodeToMemory(&pem.Block{
			Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(smallKey),
		})), 0o600)}, "1024 bits"},
		"key not rsa":       {map[string]string{app.EnvPrivateKeyFile: writeFile(t, files.dir, "k4.pem", ecKey, 0o600)}, "not an RSA private key"},
		"app id word":       {map[string]string{app.EnvAppID: "abc"}, "positive integer"},
		"app id zero":       {map[string]string{app.EnvAppID: "0"}, "positive integer"},
		"server plain http": {map[string]string{app.EnvServer: "http://zentri.example.com"}, "not loopback"},
		"server userinfo":   {map[string]string{app.EnvServer: "https://u:SENTINEL@zentri.example.com"}, "no user"},
		"server query":      {map[string]string{app.EnvServer: "https://zentri.example.com/?t=SENTINEL"}, "no user"},
		"server fragment":   {map[string]string{app.EnvServer: "https://zentri.example.com/#SENTINEL"}, "no user"},
		"server scheme":     {map[string]string{app.EnvServer: "ftp://zentri.example.com"}, "https://host"},
		"server no host":    {map[string]string{app.EnvServer: "https:///x"}, "https://host"},
		"github plain http": {map[string]string{app.EnvGitHubAPIURL: "http://github.example.com"}, "not loopback"},
		"addr":              {map[string]string{app.EnvAddr: "8090"}, "host:port"},
		"repo map bad":      {map[string]string{app.EnvRepoMapFile: writeFile(t, files.dir, "r1.json", `{"repos":{}}`, 0o600)}, "unknown field"},
		"repo map writable": {map[string]string{app.EnvRepoMapFile: writeFile(t, files.dir, "r2.json", `{"repositories":{"a/b":"`+testProject+`"}}`, 0o666)}, "others cannot write"},
		"repo map missing":  {map[string]string{app.EnvRepoMapFile: filepath.Join(files.dir, "none.json")}, "no such file"},
		"pr token kind":     {map[string]string{app.EnvPRTokenFile: writeFile(t, files.dir, "p1", "zt_s_SENTINELsession", 0o600)}, "not a zt_i_"},
		"pr token readable": {map[string]string{app.EnvPRTokenFile: writeFile(t, files.dir, "p2", "zt_i_SENTINEL", 0o604)}, "chmod 600"},
		"poll too fast":     {map[string]string{app.EnvPollInterval: "1s"}, "-poll-interval"},
		"poll not duration": {map[string]string{app.EnvPollInterval: "soon"}, "-poll-interval"},
		"automerge word":    {map[string]string{app.EnvAutomergeCheck: "yes"}, "-automerge-check"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env := files.env()
			for k, v := range tc.env {
				env[k] = v
			}
			_, err := load(env)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "SENTINEL") {
				t.Fatalf("err holds secret content: %v", err)
			}
		})
	}
}

func TestLoadConfigGroupReadableSecretAllowed(t *testing.T) {
	files := newConfigFiles(t)
	if err := os.Chmod(files.secret, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := load(files.env()); err != nil {
		t.Fatalf("err = %v, want a group-readable secret accepted", err)
	}
}
