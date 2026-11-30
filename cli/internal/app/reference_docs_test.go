// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/internal/refdoc"
)

// exitCodes describes every Exit constant. The test fails when one is
// missing here or no longer in app.go.
var exitCodes = []struct {
	name    string
	code    int
	meaning string
}{
	{"ExitOK", ExitOK, "The command succeeded."},
	{"ExitError", ExitError, "The command failed. The error is on standard error."},
	{"ExitDecision", ExitDecision, "The command needs a choice it could not ask for, off a terminal or with `--json`. The error names the flag to rerun with, such as `--resolution`, `--option`, `--text` or `--yes`."},
	{"ExitUncommitted", ExitUncommitted, "`zt done` refused a session whose checkout holds work that no commit holds."},
}

// TestReferenceDocsCLI generates the zt CLI reference from the command tree.
func TestReferenceDocsCLI(t *testing.T) {
	declared := exitConstants(t)
	var described []string
	for _, e := range exitCodes {
		described = append(described, e.name)
	}
	slices.Sort(described)
	if !slices.Equal(declared, described) {
		t.Fatalf("app.go declares the exit codes %v, but the reference describes %v; update exitCodes", declared, described)
	}

	root := NewRoot("zt", Deps{
		Stdin:  strings.NewReader(""),
		Stdout: io.Discard,
		Stderr: io.Discard,
		Getenv: func(string) string { return "" },
	})
	var b strings.Builder
	b.WriteString("The CLI ships as one binary, `zentri`, also installed as `zt`. Both names run the same commands; this page uses `zt`.\n\n")
	b.WriteString("Every command also takes `-h` or `--help`. Hidden commands that agents, hooks and sandboxes call are left out. " +
		"So are cobra's built-in `zt help [command]`, which prints a command's help, and `zt completion`, which prints a shell completion script (run `zt completion --help`).\n\n")
	b.WriteString("Settings files and environment variables are on [Configuration](/reference/configuration/) and [Environment variables](/reference/environment/).\n\n")
	b.WriteString("## Exit codes\n\n")
	var rows [][]string
	for _, e := range exitCodes {
		rows = append(rows, []string{refdoc.Code(fmt.Sprint(e.code)), e.meaning})
	}
	b.WriteString(refdoc.Table([]string{"Code", "Meaning"}, rows))
	b.WriteString("\n")
	b.WriteString(refdoc.Commands(root))
	refdoc.Check(t, refdoc.Page{
		File:        "cli.md",
		Title:       "zt CLI",
		Description: "Every zt command and flag, generated from the command tree.",
		Order:       2,
		Body:        b.String(),
	})
}

// exitConstants lists the Exit constants that app.go declares.
func exitConstants(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "app.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			for _, n := range s.(*ast.ValueSpec).Names {
				if strings.HasPrefix(n.Name, "Exit") {
					names = append(names, n.Name)
				}
			}
		}
	}
	slices.Sort(names)
	return names
}
