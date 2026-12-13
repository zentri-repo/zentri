// SPDX-License-Identifier: Apache-2.0

package refdoc

import (
	"bufio"
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// envDocs describes the environment variables the Go code reads, in
// Markdown. A variable takes its meaning from here or from a usage string
// in the code, never both and never neither, and the test fails on an
// entry the code no longer reads. def is a default the scan cannot find in
// the code; the test fails when the scan finds one too.
var envDocs = map[string]struct{ def, meaning string }{
	// zentri-server
	"ZENTRI_ADDR":                       {meaning: "Listen address."},
	"ZENTRI_DATABASE_URL":               {meaning: "Postgres URL the coordinator serves with. Required."},
	"ZENTRI_MIGRATE_DATABASE_URL":       {def: "the value of `ZENTRI_DATABASE_URL`", meaning: "Postgres URL of the schema owner, for migrations."},
	"ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE": {meaning: "File holding the first admin token. Without it, the coordinator generates the token and prints it once."},
	"ZENTRI_SLACK_RETRY_BASE":           {def: "`10s`", meaning: "First retry delay of a Slack delivery, doubling up to 15m."},
	"OTEL_EXPORTER_OTLP_ENDPOINT":       {meaning: "Turns on OpenTelemetry trace export to this endpoint. The exporter reads the other standard `OTEL_` variables itself."},
	"ZENTRI_EMBEDDER":                   {def: "`hash`", meaning: "Embedder: `hash` (offline), `ollama` or `openai`."},
	"ZENTRI_EMBED_BASE_URL":             {meaning: "Embedder URL: Ollama's root, or an OpenAI-compatible URL ending in `/v1`."},
	"ZENTRI_EMBED_MODEL":                {meaning: "Embedding model. Ollama defaults to `nomic-embed-text`, and openai needs it."},
	"ZENTRI_EMBED_API_KEY_FILE":         {meaning: "File holding the embedder's API key (openai, optional)."},
	"ZENTRI_LLM_BASE_URL":               {meaning: "OpenAI-compatible URL ending in `/v1`. Turns on the LLM steps."},
	"ZENTRI_LLM_MODEL":                  {meaning: "Chat model for the LLM steps. Required with `ZENTRI_LLM_BASE_URL`."},
	"ZENTRI_LLM_API_KEY_FILE":           {meaning: "File holding the LLM's API key (optional)."},
	"ZENTRI_LLM_RESPONSE_FORMAT":        {def: "`json_schema`", meaning: "`json_schema` or `json_object`."},
	"ZENTRI_LLM_STEPS":                  {def: "`judge`", meaning: "Comma list of `extract`, `judge` and `phrase`."},
	"ZENTRI_LLM_REASONING_EFFORT":       {meaning: "Sent as `reasoning_effort` when set. `none` turns off a model's thinking."},
	"ZENTRI_DATA_KEY_FILE":              {meaning: "File holding the 32-byte key that encrypts raw prompts. Without it, raw prompts are not kept."},
	"ZENTRI_MODEL_TIMEOUT":              {def: "`5s`", meaning: "Per-call model timeout."},

	// zentri
	"ZENTRI_CONFIG": {
		def:     "`$XDG_CONFIG_HOME/zentri/config.json` when `XDG_CONFIG_HOME` is absolute, else `zentri/config.json` in the OS config directory",
		meaning: "Path of the CLI config file. See [Configuration](/reference/configuration/).",
	},
	"XDG_CONFIG_HOME": {meaning: "Base of the default config file path, when absolute."},
	"XDG_STATE_HOME":  {meaning: "Base of the state directory, `$XDG_STATE_HOME/zentri`, when absolute. Otherwise the state directory is `~/.local/state/zentri`. It holds session records and token files."},
	"ZENTRI_PROJECT":  {meaning: "Project name or ID when `--project` is not given. Wins over the config file's `project`."},
	"ZENTRI_INVITE":   {meaning: "Invite code for `zt login` when `--invite` is not given."},
	"ZENTRI_TOKEN_STORE": {
		def:     "`auto`",
		meaning: "Where zt keeps your user token. `auto` uses the OS keychain when one answers and the config file otherwise, `file` keeps it in the config file and never touches the keychain, and `keychain` fails rather than use the file. See [Configuration](/reference/configuration/).",
	},
	"DBUS_SESSION_BUS_ADDRESS":   {meaning: "D-Bus session bus on Linux, which zt reaches the Secret Service keychain over. Without it, zt looks for the bus at `/run/user/UID/bus`. zt never starts a bus, so with none the token goes in the config file."},
	"ZENTRI_AGENT":               {meaning: "Agent command line for `zt start` when `--agent` is not given. The config file's `agent` comes before the default."},
	"ZENTRI_LAUNCHER":            {meaning: "Launcher for `zt start`, `local-dev` or `openshell`, when `--launcher` is not given. Falls back to the config file's `launcher`, then `local-dev`."},
	"ZENTRI_CREDENTIAL":          {meaning: "How the agent authenticates, `subscription` or `api-key`, when `--credential` is not given. The model router routes only an API key session."},
	"CODEX_HOME":                 {def: "`~/.codex`", meaning: "Where Codex reads its profiles. `zt start` writes the Zentri profile there."},
	"USER":                       {meaning: "Your user name on this machine. `zt quickstart` makes your default handle from it."},
	"USERNAME":                   {meaning: "The same on Windows, when `USER` is unset."},
	"HOME":                       {meaning: "The home directory. Locates `~/.codex` when `CODEX_HOME` is unset."},
	"ZENTRI_SESSION_ID":          {meaning: "ID of the agent session the process runs in. `zt start` sets it for the agent, and the hooks do nothing without it."},
	"ZENTRI_WORKTREE":            {meaning: "Worktree of the agent session. `zt start` sets it for the agent."},
	"ZENTRI_SESSION_TOKEN":       {meaning: "Session token of the agent session. Wins over `ZENTRI_SESSION_TOKEN_FILE`."},
	"ZENTRI_SESSION_TOKEN_FILE":  {meaning: "File holding the session token. `zt start` sets it for the agent. A file the group or others can read is refused."},
	"ZENTRI_EDITS_FAIL_OPEN":     {meaning: "`true` lets edits through when the coordinator is unreachable. Read only in a sandbox, where the openshell launcher sets it from the project's `edits_fail_open`."},
	"GH_TOKEN":                   {meaning: "GitHub token `zt done` opens a pull request with when `gh` is not logged in. It stays on this machine."},
	"GITHUB_TOKEN":               {meaning: "Read when `GH_TOKEN` is unset."},
	"GIT_CONFIG_COUNT":           {meaning: "Git's count of `GIT_CONFIG_KEY_n` and `GIT_CONFIG_VALUE_n` pairs. Zentri keeps the pairs and adds one that points `core.hooksPath` at the session's git hooks."},
	"ZENTRI_TMUX":                {meaning: "tmux program the local-dev launcher and `zt doctor` run."},
	"TMUX":                       {meaning: "Set inside tmux. `zt attach` then switches the client instead of attaching."},
	"SSH_CONNECTION":             {meaning: "Set by sshd. `zt join` then opens no browser and only prints the link and the code."},
	"SSH_TTY":                    {meaning: "The same as `SSH_CONNECTION`."},
	"DISPLAY":                    {meaning: "Set by X11. On Linux, `zt join` opens a browser only when this or `WAYLAND_DISPLAY` is set."},
	"WAYLAND_DISPLAY":            {meaning: "The same as `DISPLAY`, for Wayland."},
	"ZENTRI_OPENSHELL":           {meaning: "OpenShell program the openshell launcher and `zt doctor` run."},
	"ZENTRI_OPENSHELL_PROVIDERS": {meaning: "Comma list of the OpenShell providers to attach to a sandbox. No other provider is attached."},
	"ZENTRI_WORKTREE_ROOT": {
		def:     "`$XDG_DATA_HOME/zentri/worktrees` when `XDG_DATA_HOME` is absolute, else `~/.local/share/zentri/worktrees`",
		meaning: "Directory the launchers create session worktrees in.",
	},
	"XDG_DATA_HOME": {meaning: "Base of the default worktree root, when absolute."},
	// Go tests
	"ZENTRI_TEST_DATABASE_URL": {meaning: "Postgres URL the integration tests (`-tags integration`) create their databases on. Without it, they skip."},
	"ZENTRI_UPDATE_REFERENCE":  {meaning: "`1` makes the reference tests write these pages instead of checking them. `make docs-gen` sets it."},
}

// dynamicReads are the reads whose name is not a constant, by file and
// function, with why the scan still sees each name they read. The test
// fails on a dynamic read missing here, and on an entry with no such read.
var dynamicReads = map[string]string{
	"server/cmd/zentri-server/main.go envOr":                             "every caller names a constant, which the scan reads at the call",
	"server/cmd/zentri-server/models.go modelsFromEnvCached":             "reads only the env constants of the package",
	"server/cmd/zentri-server/intents_cmd.go newCalibrateCmd":            "passes modelsFromEnvCached's reads through",
	"server/cmd/zentri-server/overlap_cmd.go newOverlapCalibrateDocsCmd": "passes modelsFromEnvCached's reads through",
	"integrations/github-check/app/config.go LoadConfig":                 "reads the env of each entry in its settings table, which the scan reads",
	"cli/internal/kit/git.go gitConfigEnv":                               "reads the numbered pairs GIT_CONFIG_COUNT counts, which its meaning covers",
}

// TestReferenceDocsEnvironment generates the environment variable reference
// from a go/ast scan of the module: every Getenv, getenv, LookupEnv, and
// envOr call with a constant name, every settings table entry with an env
// field, and every constant named env... or Env... whose value is a
// variable name. Defaults come from the fallback of envOr, cmp.Or, a range
// over a literal list, or a def field.
func TestReferenceDocsEnvironment(t *testing.T) {
	s := scanEnv(t, Root(t))
	for name, v := range s.vars {
		d := envDocs[name]
		switch {
		case d.meaning == "" && len(v.usage) == 0:
			t.Errorf("%s is read in %v but not in envDocs; describe it", name, slices.Sorted(maps.Keys(v.files)))
		case d.meaning != "" && len(v.usage) > 0:
			t.Errorf("%s: envDocs describes it, but the code has the usage %q; drop the one in envDocs", name, slices.Sorted(maps.Keys(v.usage)))
		case len(v.usage) > 1:
			t.Errorf("%s: the code has more than one usage: %q", name, slices.Sorted(maps.Keys(v.usage)))
		case d.def != "" && len(v.defs) > 0:
			t.Errorf("%s: envDocs gives a default, but the code has %v; drop the one in envDocs", name, slices.Sorted(maps.Keys(v.defs)))
		case len(v.defs) > 1:
			t.Errorf("%s: the reads disagree on the default: %v", name, slices.Sorted(maps.Keys(v.defs)))
		}
	}
	for name := range envDocs {
		if s.vars[name] == nil {
			t.Errorf("envDocs describes %s, which no code reads; drop it", name)
		}
	}
	for site := range s.dynamic {
		if dynamicReads[site] == "" {
			t.Errorf("%s reads a variable whose name is not a constant; make it one, or add the site to dynamicReads with why the scan still sees every name", site)
		}
	}
	for site := range dynamicReads {
		if !s.dynamic[site] {
			t.Errorf("dynamicReads lists %s, which reads no variable by a computed name; drop it", site)
		}
	}
	if t.Failed() {
		t.FailNow()
	}

	byBinary := map[string][]string{}
	for name, v := range s.vars {
		for _, bin := range v.binaries {
			byBinary[bin] = append(byBinary[bin], name)
		}
	}
	var b strings.Builder
	b.WriteString("Each section lists the variables one program reads, from a scan of the Go code for every environment read. " +
		"`zentri` is the CLI, also installed as `zt`. A flag that sets the same thing wins over its variable.\n\n")
	b.WriteString("Paths are symbolic, not as resolved on any one machine: `~` is the home directory, and `$XDG_DATA_HOME` and the like are those variables' values.\n\n")
	for _, bin := range slices.Sorted(maps.Keys(byBinary)) {
		title := bin
		switch bin {
		case "zentri":
			title = "zentri (zt)"
		case testsBinary:
			title = "Go tests"
		}
		fmt.Fprintf(&b, "## %s\n\n", title)
		if bin == testsBinary {
			b.WriteString("No program reads these. The Go tests and `make docs-gen` do.\n\n")
		}
		var rows [][]string
		names := byBinary[bin]
		slices.Sort(names)
		for _, name := range names {
			def, meaning := envDocs[name].def, envDocs[name].meaning
			for d := range s.vars[name].defs {
				def = Code(d)
			}
			for u := range s.vars[name].usage {
				meaning = sentence(Cell(strings.ToUpper(u[:1]) + u[1:]))
			}
			rows = append(rows, []string{Code(name), cmp.Or(def, "none"), meaning})
		}
		b.WriteString(Table([]string{"Variable", "Default", "Meaning"}, rows))
		b.WriteString("\n")
	}
	b.WriteString("## Slack bot\n\nThe Slack bot is TypeScript, outside this scan. Its variables are on [Slack bot](/integrations/slack-bot/).\n")
	Check(t, Page{
		File:        "environment.md",
		Title:       "Environment variables",
		Description: "Every environment variable Zentri reads, generated from the code.",
		Order:       6,
		Body:        b.String(),
	})
}

// testsBinary stands for the code no program imports.
const testsBinary = "~tests"

var envName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// envConst is a constant name that holds a variable name by convention.
var envConst = regexp.MustCompile(`^[eE]nv[A-Z]`)

// readers are the calls whose first argument names a variable.
var readers = []string{"Getenv", "getenv", "LookupEnv", "envOr"}

type envVar struct {
	pkgs     map[string]bool // import paths that read it
	files    map[string]bool
	defs     map[string]bool // defaults the code gives
	usage    map[string]bool // meanings the code gives
	binaries []string
}

type envScanResult struct {
	vars    map[string]*envVar
	dynamic map[string]bool // "file func" of reads by a computed name
}

type goFile struct {
	rel, pkg string
	f        *ast.File
}

func scanEnv(t *testing.T, root string) envScanResult {
	t.Helper()
	module := modulePath(t, root)
	var files []goFile
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			name := d.Name()
			if rel != "." && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || name == "node_modules" || rel == "web") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		pkg := module
		if dir := path.Dir(rel); dir != "." {
			pkg += "/" + dir
		}
		files = append(files, goFile{rel: rel, pkg: pkg, f: f})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	consts := map[string]map[string]string{} // package, name, value
	imports := map[string]map[string]bool{}
	var mains []string
	for _, gf := range files {
		if consts[gf.pkg] == nil {
			consts[gf.pkg], imports[gf.pkg] = map[string]string{}, map[string]bool{}
		}
		if gf.f.Name.Name == "main" && !slices.Contains(mains, gf.pkg) {
			mains = append(mains, gf.pkg)
		}
		for _, im := range gf.f.Imports {
			imports[gf.pkg][mustUnquote(t, im.Path.Value)] = true
		}
		for _, decl := range gf.f.Decls {
			g, ok := decl.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, spec := range g.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if i < len(vs.Values) {
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							consts[gf.pkg][n.Name] = mustUnquote(t, lit.Value)
						}
					}
				}
			}
		}
	}

	r := envScanResult{vars: map[string]*envVar{}, dynamic: map[string]bool{}}
	add := func(name string, gf goFile) *envVar {
		v := r.vars[name]
		if v == nil {
			v = &envVar{pkgs: map[string]bool{}, files: map[string]bool{}, defs: map[string]bool{}, usage: map[string]bool{}}
			r.vars[name] = v
		}
		v.pkgs[gf.pkg], v.files[gf.rel] = true, true
		return v
	}
	for _, gf := range files {
		alias := map[string]string{}
		for _, im := range gf.f.Imports {
			p := mustUnquote(t, im.Path.Value)
			name := path.Base(p)
			if im.Name != nil {
				name = im.Name.Name
			}
			alias[name] = p
		}
		// resolve returns the string a literal or a constant holds.
		resolve := func(e ast.Expr) (string, bool) {
			switch e := e.(type) {
			case *ast.BasicLit:
				if e.Kind == token.STRING {
					return mustUnquote(t, e.Value), true
				}
			case *ast.Ident:
				v, ok := consts[gf.pkg][e.Name]
				return v, ok
			case *ast.SelectorExpr:
				if x, ok := e.X.(*ast.Ident); ok {
					v, ok := consts[alias[x.Name]][e.Sel.Name]
					return v, ok
				}
			}
			return "", false
		}
		// read returns the variable a reader call names.
		read := func(e ast.Expr) (string, bool) {
			call, ok := e.(*ast.CallExpr)
			if !ok || !slices.Contains(readers, callee(call)) || len(call.Args) == 0 {
				return "", false
			}
			name, ok := resolve(call.Args[0])
			return name, ok && envName.MatchString(name)
		}
		for name, value := range consts[gf.pkg] {
			if envConst.MatchString(name) && envName.MatchString(value) && declares(gf.f, name) {
				add(value, gf)
			}
		}
		for _, decl := range gf.f.Decls {
			fn := "package"
			if fd, ok := decl.(*ast.FuncDecl); ok {
				fn = fd.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					if slices.Contains(readers, callee(n)) && len(n.Args) > 0 {
						name, ok := read(n)
						if !ok {
							r.dynamic[gf.rel+" "+fn] = true
							break
						}
						v := add(name, gf)
						// envOr(name, fallback)
						if d, ok := resolve(n.Args[len(n.Args)-1]); ok && callee(n) == "envOr" && len(n.Args) == 2 {
							v.defs[d] = true
						}
					}
					// cmp.Or(read, ..., fallback)
					if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Or" && len(n.Args) > 1 {
						if x, ok := sel.X.(*ast.Ident); ok && alias[x.Name] == "cmp" {
							name, ok := read(n.Args[0])
							d, dok := resolve(n.Args[len(n.Args)-1])
							if ok && dok {
								add(name, gf).defs[d] = true
							}
						}
					}
				case *ast.RangeStmt:
					// for _, s := range []string{read, ..., fallback}: the first
					// value that is set wins.
					lit, ok := n.X.(*ast.CompositeLit)
					if !ok || len(lit.Elts) < 2 {
						break
					}
					name, ok := read(lit.Elts[0])
					last, lok := lit.Elts[len(lit.Elts)-1].(*ast.BasicLit)
					if ok && lok && last.Kind == token.STRING {
						add(name, gf).defs[mustUnquote(t, last.Value)] = true
					}
				case *ast.CompositeLit:
					// A settings table entry: {env: name, def: fallback, usage: meaning}.
					fields := map[string]ast.Expr{}
					for _, e := range n.Elts {
						if kv, ok := e.(*ast.KeyValueExpr); ok {
							if k, ok := kv.Key.(*ast.Ident); ok {
								fields[k.Name] = kv.Value
							}
						}
					}
					name, ok := resolve(fields["env"])
					if !ok || !envName.MatchString(name) {
						break
					}
					v := add(name, gf)
					if d, ok := resolve(fields["def"]); ok && d != "" {
						v.defs[d] = true
					}
					if u, ok := resolve(fields["usage"]); ok && u != "" {
						v.usage[u] = true
					}
				}
				return true
			})
		}
	}

	// Each program reads what its package and the module packages it
	// imports read.
	for _, main := range mains {
		reach := map[string]bool{main: true}
		queue := []string{main}
		for len(queue) > 0 {
			p := queue[0]
			queue = queue[1:]
			for im := range imports[p] {
				if consts[im] != nil && !reach[im] {
					reach[im] = true
					queue = append(queue, im)
				}
			}
		}
		for _, v := range r.vars {
			for p := range v.pkgs {
				if reach[p] {
					v.binaries = append(v.binaries, path.Base(main))
					break
				}
			}
		}
	}
	for _, v := range r.vars {
		if len(v.binaries) == 0 {
			v.binaries = []string{testsBinary}
		}
	}
	return r
}

// callee is the name a call calls: f for f(x) and x.f(y).
func callee(c *ast.CallExpr) string {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

// declares reports whether f declares the package-level constant name.
func declares(f *ast.File, name string) bool {
	for _, decl := range f.Decls {
		if g, ok := decl.(*ast.GenDecl); ok && g.Tok == token.CONST {
			for _, spec := range g.Specs {
				for _, n := range spec.(*ast.ValueSpec).Names {
					if n.Name == name {
						return true
					}
				}
			}
		}
	}
	return false
}

func mustUnquote(t *testing.T, s string) string {
	t.Helper()
	v, err := strconv.Unquote(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func modulePath(t *testing.T, root string) string {
	t.Helper()
	f, err := os.Open(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if m, ok := strings.CutPrefix(sc.Text(), "module "); ok {
			return strings.TrimSpace(m)
		}
	}
	t.Fatal("go.mod names no module")
	return ""
}
