// SPDX-License-Identifier: Apache-2.0

package symbols

import (
	"errors"
	"testing"
)

func TestNormalize(t *testing.T) {
	for _, c := range []struct {
		kind Kind
		in   string
		want string
	}{
		{Func, "ParseHTTPRequest", "parse_http_request"},
		{Func, "parse_http_request", "parse_http_request"},
		{Func, "Parse.HTTPRequest", "parse_http_request"},
		{Func, "base64Encode", "base64_encode"},
		{Type, "Server", "server"},
		{Component, "InvoiceTable", "invoice_table"},
		{Func, "__", ""},
		{Route, "GET /v1/users/:id/", "get /v1/users/{}"},
		{Route, "post /v1/users/{user_id}/invites", "post /v1/users/{}/invites"},
		{Route, "/api/items/[slug]", "any /api/items/{}"},
		{Route, "DELETE /x/<int:id>?q=1", "delete /x/{}"},
		{Route, "GET /", "get /"},
		{Table, "invoice_items", "invoice_items"},
		{Migration, "00005_add_invoice_items", "add_invoice_items"},
		{Migration, "00005", "00005"},
	} {
		if got := Normalize(c.kind, c.in); got != c.want {
			t.Errorf("Normalize(%s, %q) = %q, want %q", c.kind, c.in, got, c.want)
		}
	}
}

func TestValidate(t *testing.T) {
	ok := Symbol{Kind: Func, Name: "ParseInvoice", Path: "internal/a.go", Lang: "go", Signature: "func ParseInvoice(b []byte) (Invoice, error)"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid record: %v", err)
	}
	for name, c := range map[string]struct {
		mut  func(*Symbol)
		want error
	}{
		"kind":      {func(s *Symbol) { s.Kind = "class" }, ErrKind},
		"empty":     {func(s *Symbol) { s.Name = "" }, ErrName},
		"newline":   {func(s *Symbol) { s.Name = "a\nb" }, ErrName},
		"punct":     {func(s *Symbol) { s.Name = "--" }, ErrNormalized},
		"abs path":  {func(s *Symbol) { s.Path = "/etc/passwd" }, ErrPath},
		"dot path":  {func(s *Symbol) { s.Path = "a/../b.go" }, ErrPath},
		"lang":      {func(s *Symbol) { s.Lang = "cobol" }, ErrLang},
		"signature": {func(s *Symbol) { s.Signature = string(make([]byte, 201)) }, ErrSignature},
		"doc tab":   {func(s *Symbol) { s.Doc = "a\tb" }, ErrDoc},
	} {
		s := ok
		c.mut(&s)
		if err := s.Validate(); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}

func TestOneLine(t *testing.T) {
	if got := OneLine("  a\n\tb  c\x00d ", 10); got != "a b cd" {
		t.Errorf("OneLine = %q", got)
	}
	if got := OneLine("héllo wörld", 5); got != "héllo" {
		t.Errorf("OneLine cut = %q", got)
	}
}

func TestDiff(t *testing.T) {
	base := []Symbol{{Kind: Func, Name: "A", Signature: "func A()"}, {Kind: Func, Name: "B", Signature: "func B()"}}
	head := []Symbol{{Kind: Func, Name: "A", Signature: "func A()"}, {Kind: Func, Name: "B", Signature: "func B(x int)"}, {Kind: Type, Name: "C"}}
	got := Diff(base, head)
	if len(got) != 2 || got[0].Name != "B" || got[1].Name != "C" {
		t.Errorf("Diff = %+v", got)
	}
	if len(Diff(nil, head)) != 3 {
		t.Error("Diff(nil, head) must keep every record")
	}
}
