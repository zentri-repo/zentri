// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/internal/refdoc"
)

// configDocs describes each field of the CLI config file, by JSON name. The
// test fails on a field missing here and on an entry with no field.
var configDocs = map[string]string{
	"server": "Coordinator URL. `zt login --server` sets it.",
	"token":  "Your user token, when `token_store` is `file`. A secret, which `zt login` writes and never prints.",
	"token_store": "Where your token is: `keychain` for the OS keychain, or `file` for this file. zt sets it. " +
		"Unless `ZENTRI_TOKEN_STORE` is `file`, zt moves a token it finds in this file to the keychain the next time it loads it, " +
		"and drops it from the file once the keychain gives it back.",
	"handle":   "Your handle, as the coordinator reported it at login. With the token in the keychain, zt finds it by handle and server.",
	"project":  "Default project, by name or ID. `zt login --project` sets it, and `--project` and `ZENTRI_PROJECT` win over it.",
	"agent":    "Default agent command line for `zt start`. `--agent` and `ZENTRI_AGENT` win over it, and with none of them zt runs `claude`.",
	"launcher": "Default launcher for `zt start`. `--launcher` and `ZENTRI_LAUNCHER` win over it.",
}

// routerDocs describes each field of the router settings, by its path in
// the document. The test fails on a field missing here and on an entry with
// no field.
var routerDocs = map[string]string{
	"enabled":                 "Turns the router on. It routes only sessions started with `--credential api-key`.",
	"models":                  "Each agent's two models, by agent kind. An agent left out keeps its own model.",
	"models.<agent>.cheap":    "Model for a prompt the rules call cheap. Required for a listed agent.",
	"models.<agent>.frontier": "Model for a prompt the rules call frontier. Required for a listed agent.",
	"frontier_terms":          "Words that pick the frontier model when a prompt holds one, added to the built-in ones `zt router show` lists.",
	"cheap_terms":             "Words that pick the cheap model when a prompt holds one, added to the built-in ones `zt router show` lists.",
	"llm":                     "Lets the coordinator's LLM decide a prompt no rule decides, when the coordinator has one.",
}

// TestReferenceDocsConfiguration generates the configuration reference from
// the config and router settings types, and checks what the page says about
// reading them against the code that does.
func TestReferenceDocsConfiguration(t *testing.T) {
	var b strings.Builder
	b.WriteString("Zentri reads three settings files, all JSON. The coordinator reads none: `zentri-server` takes flags and environment variables, " +
		"on [zentri-server CLI](/reference/server-cli/) and [Environment variables](/reference/environment/).\n\n")
	b.WriteString("## CLI config file\n\n")
	b.WriteString("`zt login` and `zt join` write the file, and zt reads your server and defaults from it. Its path is the first of these that applies. " +
		"`~` is your home directory.\n\n")
	for i, p := range configPaths(t) {
		fmt.Fprintf(&b, "%d. %s\n", i+1, p)
	}
	b.WriteString("\n")
	checkConfigMode(t)
	b.WriteString("zt writes the file with mode `0600` in a `0700` directory, and refuses to read one the group or others can read.\n\n")
	b.WriteString(tokenStoreDoc(t))
	var rows [][]string
	for _, f := range jsonFields(t, reflect.TypeFor[local.Config](), "") {
		required := "no"
		if configRequired(t, f.index) {
			required = "yes"
		}
		rows = append(rows, []string{refdoc.Code(f.path), f.typ, required, configDocs[f.path]})
	}
	checkDocs(t, "configDocs", configDocs, rows)
	for _, r := range rows {
		if r[0] == "`launcher`" {
			r[3] += " " + launcherNames()
		}
	}
	b.WriteString(refdoc.Table([]string{"Field", "Type", "Required", "Description"}, rows))

	b.WriteString("\n## Project file\n\n")
	b.WriteString("A repository may hold `zentri/project.json`, at its top. Only `zt join` reads it, and it asks before it uses the address. " +
		"Flags win over the file. See [Join a project](/guides/join-a-project/).\n\n")
	b.WriteString("| Field | Type | Required | Description |\n| --- | --- | --- | --- |\n")
	b.WriteString("| `project` | string | no | Project name. `--project` supplies it when the file does not. |\n")
	b.WriteString("| `server` | string | no | Coordinator URL. It must use `https`, except on loopback. `--server` supplies it when the file does not. |\n")
	b.WriteString("\n## Router settings file\n\n")
	b.WriteString("`zt router set --file FILE` replaces a project's model router settings with this document, " +
		"and [zt router set](/reference/cli/#zt-router-set) shows an example. Only a lead of the project may set them.\n\n")
	checkRouterFile(t)
	fmt.Fprintf(&b, "zt refuses a file over %d KiB, more than one JSON value, and a field not listed here. A field left out is off or empty.\n\n", maxRouterFile>>10)
	rows = nil
	for _, f := range jsonFields(t, reflect.TypeFor[client.RouterConfig](), "agent") {
		rows = append(rows, []string{refdoc.Code(f.path), f.typ, f.zero, routerDocs[f.path]})
	}
	checkDocs(t, "routerDocs", routerDocs, rows)
	b.WriteString(refdoc.Table([]string{"Field", "Type", "Default", "Description"}, rows))
	b.WriteString("\n" + routerLimits(t))

	refdoc.Check(t, refdoc.Page{
		File:        "configuration.md",
		Title:       "Configuration",
		Description: "The CLI config file and the router settings file, generated from the code.",
		Order:       5,
		Body:        b.String(),
	})
}

// configPaths lists where local.ConfigPath looks, with the variables in
// symbolic form. It asks ConfigPath with a stand-in value for each variable.
func configPaths(t *testing.T) []string {
	t.Helper()
	ask := func(env map[string]string) string {
		p, err := local.ConfigPath(func(k string) string { return env[k] })
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range env {
			p = strings.Replace(p, v, "$"+k, 1)
		}
		return filepath.ToSlash(p)
	}
	osDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	inOSDir, err := filepath.Rel(osDir, ask(map[string]string{"XDG_CONFIG_HOME": "relative"}))
	if err != nil {
		t.Fatal(err)
	}
	return []string{
		refdoc.Code(ask(map[string]string{"ZENTRI_CONFIG": "/ZENTRI_CONFIG"})) + ", when `ZENTRI_CONFIG` is set.",
		refdoc.Code(ask(map[string]string{"XDG_CONFIG_HOME": "/XDG_CONFIG_HOME"})) + ", when `XDG_CONFIG_HOME` is absolute.",
		refdoc.Code(filepath.ToSlash(inOSDir)) + " in the OS config directory, `~/Library/Application Support` on macOS and `~/.config` on Linux.",
	}
}

// jsonField is a field of a JSON document: its path, JSON type, the value a
// document that leaves it out gets, and its index in the Go struct.
type jsonField struct {
	path, typ, zero string
	index           int
}

// jsonFields lists the fields of a struct by their JSON names, sorted, with
// the fields of a map's struct values under path.<mapKey>.
func jsonFields(t *testing.T, typ reflect.Type, mapKey string) []jsonField {
	t.Helper()
	var out []jsonField
	for i := range typ.NumField() {
		sf := typ.Field(i)
		name, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if !sf.IsExported() || name == "-" || name == "" {
			t.Fatalf("%s.%s has no JSON name", typ, sf.Name)
		}
		f := jsonField{path: name, index: i}
		switch k := sf.Type.Kind(); {
		case k == reflect.Bool:
			f.typ, f.zero = "boolean", "`false`"
		case k == reflect.String:
			f.typ, f.zero = "string", "none"
		case k == reflect.Slice && sf.Type.Elem().Kind() == reflect.String:
			f.typ, f.zero = "array of string", "empty"
		case k == reflect.Map && sf.Type.Elem().Kind() == reflect.Struct:
			f.typ, f.zero = "object", "empty"
			for _, sub := range jsonFields(t, sf.Type.Elem(), mapKey) {
				sub.path = name + ".<" + mapKey + ">." + sub.path
				out = append(out, sub)
			}
		default:
			t.Fatalf("%s.%s is a %s, which the page does not render", typ, sf.Name, sf.Type)
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b jsonField) int { return strings.Compare(a.path, b.path) })
	return out
}

// checkDocs fails on a row docs does not describe and on an entry of docs
// with no row.
func checkDocs(t *testing.T, name string, docs map[string]string, rows [][]string) {
	t.Helper()
	var fields []string
	for _, r := range rows {
		f := strings.Trim(r[0], "`")
		fields = append(fields, f)
		if docs[f] == "" {
			t.Errorf("%s is a field, but %s does not describe it", f, name)
		}
	}
	for _, f := range slices.Sorted(maps.Keys(docs)) {
		if !slices.Contains(fields, f) {
			t.Errorf("%s describes %s, which is not a field; drop it", name, f)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

// configRequired reports whether local.LoadConfig refuses a config that
// leaves field i empty and sets every other.
func configRequired(t *testing.T, i int) bool {
	t.Helper()
	var c local.Config
	v := reflect.ValueOf(&c).Elem()
	for j := range v.NumField() {
		if j != i {
			v.Field(j).SetString("x")
		}
	}
	if c.TokenStore != "" {
		c.TokenStore = local.TokenInKeychain // it takes only its own values
	}
	_, err := local.LoadConfig(writeConfig(t, c, 0o600))
	return err != nil
}

// tokenStoreDoc says where the user token lives. It checks the names it
// gives against the code.
func tokenStoreDoc(t *testing.T) string {
	t.Helper()
	for _, p := range []local.TokenPolicy{local.PolicyAuto, local.PolicyFile, local.PolicyKeychain} {
		if got, err := local.ParseTokenPolicy(string(p)); err != nil || got != p {
			t.Fatalf("ZENTRI_TOKEN_STORE=%s is not a policy: %v", p, err)
		}
	}
	if got, _ := local.ParseTokenPolicy(""); got != local.PolicyAuto {
		t.Fatalf("the default policy is %s, the page says auto", got)
	}
	return fmt.Sprintf("zt keeps your token in the OS keychain when one answers: the macOS Keychain, the Windows Credential Manager, "+
		"or the Secret Service on Linux. The entry has service %s and account %s. "+
		"With no keychain, as in an SSH session, a container or CI, the token goes in this file. "+
		"`ZENTRI_TOKEN_STORE` picks the store: `%s` (the default) tries the keychain first, `%s` never touches it, "+
		"and `%s` fails rather than use the file. `zt status` and `zt doctor` say which store holds the token, "+
		"and `zt logout` removes it from both.\n\n",
		refdoc.Code(local.KeychainService), refdoc.Code(local.KeychainAccount("SERVER", "HANDLE")),
		local.PolicyAuto, local.PolicyFile, local.PolicyKeychain)
}

// launcherNames lists the launchers zt start knows, default first.
func launcherNames() string {
	var names []string
	for i, l := range SystemDeps().launchers() {
		n := refdoc.Code(l.Name())
		if i == 0 {
			n += " (the default)"
		}
		names = append(names, n)
	}
	if len(names) == 1 {
		return "The launcher is " + names[0] + "."
	}
	return "The launchers are " + series(names, "and") + "."
}

// series joins items as a sentence does, with conj before the last.
func series(items []string, conj string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " " + conj + " " + items[len(items)-1]
}

// checkConfigMode fails unless local.SaveConfig writes the modes the page
// names, and local.LoadConfig reads a config that only its owner can read
// and refuses one the group or others can read.
func checkConfigMode(t *testing.T) {
	t.Helper()
	c := local.Config{Server: "x", Token: "x"}
	p := filepath.Join(t.TempDir(), "zentri", "config.json")
	if err := local.SaveConfig(p, c); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{p: 0o600, filepath.Dir(p): 0o700} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Fatalf("SaveConfig leaves %s with mode %04o; the page says %04o", filepath.Base(path), got, want)
		}
	}
	if _, err := local.LoadConfig(writeConfig(t, c, 0o600)); err != nil {
		t.Fatalf("LoadConfig refuses a 0600 config: %v", err)
	}
	for _, mode := range []os.FileMode{0o640, 0o604} {
		if _, err := local.LoadConfig(writeConfig(t, c, mode)); err == nil {
			t.Fatalf("LoadConfig reads a %04o config, which the page says zt refuses", mode)
		}
	}
}

func writeConfig(t *testing.T, c local.Config, mode os.FileMode) string {
	t.Helper()
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// checkRouterFile fails unless readRouterFile refuses what the page says it
// refuses and reads an empty document as all off.
func checkRouterFile(t *testing.T) {
	t.Helper()
	read := func(s string) (client.RouterConfig, error) {
		return Deps{Stdin: strings.NewReader(s)}.readRouterFile("-")
	}
	for name, doc := range map[string]string{
		"an unknown field":        `{"enabled": true, "enable": true}`,
		"two JSON values":         `{} {}`,
		"a file over the maximum": `{"cheap_terms": ["` + strings.Repeat("a", maxRouterFile) + `"]}`,
	} {
		if _, err := read(doc); err == nil {
			t.Errorf("readRouterFile reads %s, which the page says zt refuses", name)
		}
	}
	cfg, err := read(`{}`)
	if err != nil || !reflect.ValueOf(cfg).IsZero() {
		t.Errorf("readRouterFile reads {} as %+v, %v; the page says a field left out is off or empty", cfg, err)
	}
}

// routerLimits says how the coordinator validates the settings. The router
// and domain packages are internal to the server, so this reads their
// declarations with go/ast, and checks that the coordinator's settings have
// the fields the CLI sends.
func routerLimits(t *testing.T) string {
	t.Helper()
	root := refdoc.Root(t)
	cfg := goDecls(t, filepath.Join(root, "server/internal/router/config.go"))
	dom := goDecls(t, filepath.Join(root, "server/internal/domain/domain.go"))

	for _, s := range []struct {
		server string
		client reflect.Type
	}{{"Config", reflect.TypeFor[client.RouterConfig]()}, {"Models", reflect.TypeFor[client.RouterModels]()}} {
		var want []string
		for i := range s.client.NumField() {
			name, _, _ := strings.Cut(s.client.Field(i).Tag.Get("json"), ",")
			want = append(want, name)
		}
		if got := cfg.jsonNames[s.server]; !slices.Equal(got, want) {
			t.Fatalf("the coordinator's router.%s has the JSON fields %v, but the CLI's %s has %v", s.server, got, s.client, want)
		}
	}
	var kinds []string
	for _, e := range dom.composite(t, "AgentKinds") {
		kinds = append(kinds, refdoc.Code(dom.value(t, e)))
	}
	slices.Sort(kinds)
	return fmt.Sprintf("The coordinator checks the settings when they arrive. An agent kind is one of %s. "+
		"A model name matches %s. Each term list holds at most %s terms, each one word that matches %s, at most %s bytes long. "+
		"The coordinator lowercases, sorts and deduplicates the terms.\n",
		series(kinds, "or"), refdoc.Code(cfg.regexp(t, "modelName")),
		cfg.value(t, ast.NewIdent("MaxTerms")), refdoc.Code(cfg.regexp(t, "termRE")), cfg.value(t, ast.NewIdent("maxTermLen")))
}

// decls are a Go file's package-level constants, variables and the JSON
// field names of its structs, by name.
type decls struct {
	consts    map[string]string
	vars      map[string]ast.Expr
	jsonNames map[string][]string
}

func goDecls(t *testing.T, file string) decls {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	d := decls{consts: map[string]string{}, vars: map[string]ast.Expr{}, jsonNames: map[string][]string{}}
	for _, decl := range f.Decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range g.Specs {
			switch s := spec.(type) {
			case *ast.ValueSpec:
				for i, n := range s.Names {
					if i >= len(s.Values) {
						continue
					}
					if lit, ok := s.Values[i].(*ast.BasicLit); ok && g.Tok == token.CONST {
						d.consts[n.Name] = lit.Value
					} else if g.Tok == token.VAR {
						d.vars[n.Name] = s.Values[i]
					}
				}
			case *ast.TypeSpec:
				st, ok := s.Type.(*ast.StructType)
				if !ok {
					continue
				}
				for _, field := range st.Fields.List {
					if field.Tag == nil {
						continue
					}
					tag, err := strconv.Unquote(field.Tag.Value)
					if err != nil {
						t.Fatal(err)
					}
					name, _, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ",")
					d.jsonNames[s.Name.Name] = append(d.jsonNames[s.Name.Name], name)
				}
			}
		}
	}
	return d
}

// value is the literal value of the constant e names, unquoted.
func (d decls) value(t *testing.T, e ast.Expr) string {
	t.Helper()
	id, ok := e.(*ast.Ident)
	if !ok || d.consts[id.Name] == "" {
		t.Fatalf("%v is not a constant with a literal value", e)
	}
	if v, err := strconv.Unquote(d.consts[id.Name]); err == nil {
		return v
	}
	return d.consts[id.Name]
}

// composite is the elements of the composite literal variable name holds.
func (d decls) composite(t *testing.T, name string) []ast.Expr {
	t.Helper()
	lit, ok := d.vars[name].(*ast.CompositeLit)
	if !ok {
		t.Fatalf("%s is not a composite literal", name)
	}
	return lit.Elts
}

// regexp is the pattern the variable name compiles with
// regexp.MustCompile.
func (d decls) regexp(t *testing.T, name string) string {
	t.Helper()
	call, ok := d.vars[name].(*ast.CallExpr)
	if ok && len(call.Args) == 1 {
		if lit, ok := call.Args[0].(*ast.BasicLit); ok {
			if v, err := strconv.Unquote(lit.Value); err == nil {
				return v
			}
		}
	}
	t.Fatalf("%s is not a regexp.MustCompile of a literal", name)
	return ""
}
