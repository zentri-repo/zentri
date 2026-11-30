// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"

	"zentri.dev/zentri/internal/refdoc"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
)

// shownKeywords are the schema keywords the page renders. The test fails on
// any other, so a new keyword cannot drop out of the docs unseen.
var shownKeywords = []string{
	"additionalProperties", "default", "description", "enum", "format", "items", "maxItems", "maxLength",
	"maximum", "minItems", "minLength", "minimum", "properties", "required", "type",
}

// TestReferenceDocsMCPTools generates the MCP tool reference from the tool
// table: each tool's description, input schema, annotations, actions, and
// the session token scopes that authorize them.
func TestReferenceDocsMCPTools(t *testing.T) {
	var b strings.Builder
	b.WriteString("The coordinator serves these tools at `POST /mcp`, stateless, to session tokens only. " +
		"`zt start` gives each agent the MCP server `zt mcp`, which forwards calls there with the session's token. " +
		"See [Generic MCP client](/agents/generic-mcp/) to connect another agent.\n\n")
	b.WriteString("Every client gets these instructions when it initializes:\n\n")
	fmt.Fprintf(&b, "> %s\n\n", refdoc.Text(Instructions))
	scopes := slices.Clone(auth.SessionScopes)
	slices.Sort(scopes)
	codes := make([]string, len(scopes))
	for i, s := range scopes {
		codes[i] = refdoc.Code(s)
	}
	fmt.Fprintf(&b, "Each tool lists the authorization actions it may take and the session token scopes that allow them. "+
		"A session token carries every session scope: %s. A schema rejects any property it does not list, and a length counts characters.\n\n", strings.Join(codes, ", "))

	sorted := slices.SortedFunc(slices.Values(tools), func(a, b tool) int { return cmp.Compare(a.def.Name, b.def.Name) })
	for _, tl := range sorted {
		d := tl.def
		fmt.Fprintf(&b, "## %s\n\n%s\n\n", d.Name, refdoc.Text(d.Description))
		actions := make([]string, len(tl.actions))
		for i, a := range tl.actions {
			actions[i] = string(a)
		}
		slices.Sort(actions)
		for i, a := range actions {
			actions[i] = refdoc.Code(a)
		}
		fmt.Fprintf(&b, "Actions: %s. Scopes: %s.\n\n", strings.Join(actions, ", "), scopesFor(t, d.Name, tl.actions))
		fmt.Fprintf(&b, "Annotations: %s.\n\n", annotations(t, d.Annotations))
		schema, ok := d.InputSchema.(*jsonschema.Schema)
		if !ok {
			t.Fatalf("%s: input schema is a %T, not a *jsonschema.Schema", d.Name, d.InputSchema)
		}
		checkKeywords(t, d.Name, schema)
		rows := params(schema, "")
		if len(rows) == 0 {
			b.WriteString("No parameters.\n\n")
			continue
		}
		b.WriteString(refdoc.Table([]string{"Parameter", "Type", "Required", "Description", "Limits"}, rows))
		b.WriteString("\n")
	}
	refdoc.Check(t, refdoc.Page{
		File:        "mcp-tools.md",
		Title:       "MCP tools",
		Description: "Every MCP tool the coordinator serves, generated from the tool schemas.",
		Order:       4,
		Body:        b.String(),
	})
}

// scopesFor finds the smallest sets of session scopes that authorize every
// action of a tool. Each action acts on the caller's own session, or else on
// another session in its project.
func scopesFor(t *testing.T, name string, actions []auth.Action) string {
	t.Helper()
	org, project, own, other := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	allowed := func(scopes []string) bool {
		p := auth.Principal{Kind: domain.TokenSession, OrgID: org, ProjectID: project, SessionID: own, Scopes: scopes}
		for _, a := range actions {
			if auth.Authorize(p, a, auth.Resource{OrgID: org, ProjectID: project, SessionID: own}) == auth.Deny &&
				auth.Authorize(p, a, auth.Resource{OrgID: org, ProjectID: project, SessionID: other}) == auth.Deny {
				return false
			}
		}
		return true
	}
	all := auth.SessionScopes
	if !allowed(all) {
		t.Fatalf("%s: a session token with every scope may not take its actions", name)
	}
	var minimal [][]string
	for mask := range 1 << len(all) {
		var set []string
		for i, s := range all {
			if mask&(1<<i) != 0 {
				set = append(set, s)
			}
		}
		if !allowed(set) {
			continue
		}
		covered := slices.ContainsFunc(minimal, func(m []string) bool {
			return !slices.ContainsFunc(m, func(s string) bool { return !slices.Contains(set, s) })
		})
		if !covered {
			minimal = slices.DeleteFunc(minimal, func(m []string) bool {
				return !slices.ContainsFunc(set, func(s string) bool { return !slices.Contains(m, s) })
			})
			minimal = append(minimal, set)
		}
	}
	var alts []string
	for _, set := range minimal {
		if len(set) == 0 {
			return "none beyond the session token"
		}
		slices.Sort(set)
		codes := make([]string, len(set))
		for i, s := range set {
			codes[i] = refdoc.Code(s)
		}
		alts = append(alts, strings.Join(codes, " and "))
	}
	slices.Sort(alts)
	return strings.Join(alts, ", or ")
}

func annotations(t *testing.T, a any) string {
	t.Helper()
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, refdoc.Code(fmt.Sprintf("%s: %v", k, m[k])))
	}
	if len(out) == 0 {
		return "none"
	}
	return strings.Join(out, ", ")
}

// checkKeywords fails on a schema keyword the page does not render.
func checkKeywords(t *testing.T, name string, s *jsonschema.Schema) {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		m, ok := v.(map[string]any)
		if !ok {
			return
		}
		// The page says every schema refuses unlisted properties.
		if m["type"] == "object" && m["additionalProperties"] != false {
			t.Errorf("%s: the object at %s takes unlisted properties, which the page says no schema does", name, path)
		}
		for k, sub := range m {
			if !slices.Contains(shownKeywords, k) {
				t.Errorf("%s: schema keyword %q at %s is not on the page; render it and add it to shownKeywords", name, k, path)
			}
			switch k {
			case "items":
				walk(path+"[]", sub)
			case "properties":
				for p, ps := range sub.(map[string]any) {
					walk(path+"."+p, ps)
				}
			}
		}
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	walk(name, v)
}

// params renders an object schema's properties as table rows, sorted by
// name, with the properties of array items as name[].property.
func params(s *jsonschema.Schema, prefix string) [][]string {
	var rows [][]string
	for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
		p := s.Properties[name]
		full := prefix + name
		required := "no"
		if slices.Contains(s.Required, name) {
			required = "yes"
		}
		typ := p.Type
		var limits []string
		limits = append(limits, schemaLimits(p, "")...)
		if p.Items != nil {
			typ = "array of " + p.Items.Type
			limits = append(limits, schemaLimits(p.Items, "each item ")...)
		}
		rows = append(rows, []string{refdoc.Code(full), typ, required, refdoc.Cell(p.Description), strings.Join(limits, "; ")})
		if p.Items != nil && len(p.Items.Properties) > 0 {
			rows = append(rows, params(p.Items, full+"[].")...)
		}
		if len(p.Properties) > 0 {
			rows = append(rows, params(p, full+".")...)
		}
	}
	return rows
}

func schemaLimits(s *jsonschema.Schema, lead string) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, lead+fmt.Sprintf(format, args...)) }
	if s.Format != "" {
		add("format %s", refdoc.Code(s.Format))
	}
	if r := span(num(s.MinLength), num(s.MaxLength)); r != "" {
		add("length %s", r)
	}
	if r := span(num(s.MinItems), num(s.MaxItems)); r != "" {
		add("items %s", r)
	}
	if r := span(num(s.Minimum), num(s.Maximum)); r != "" {
		add("value %s", r)
	}
	if len(s.Enum) > 0 {
		vs := make([]string, len(s.Enum))
		for i, v := range s.Enum {
			vs[i] = refdoc.Code(fmt.Sprint(v))
		}
		add("one of %s", strings.Join(vs, ", "))
	}
	if len(s.Default) > 0 {
		add("default %s", refdoc.Code(string(s.Default)))
	}
	return out
}

// num formats an optional schema bound; "" means unset.
func num[T int | float64](v *T) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(float64(*v), 'g', -1, 64)
}

// span says a range: "1 to 50", "at least 1", or "at most 50".
func span(lo, hi string) string {
	switch {
	case lo != "" && hi != "":
		return lo + " to " + hi
	case lo != "":
		return "at least " + lo
	case hi != "":
		return "at most " + hi
	}
	return ""
}
