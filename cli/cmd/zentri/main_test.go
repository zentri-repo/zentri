// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionFlagAndSubcommand(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"version"}} {
		var out bytes.Buffer
		cmd := newRootCmd()
		cmd.SetOut(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.HasPrefix(out.String(), "zentri ") {
			t.Fatalf("%v: got %q", args, out.String())
		}
	}
}

func TestCommandName(t *testing.T) {
	for arg0, want := range map[string]string{
		"zt":                 "zt",
		"/usr/local/bin/zt":  "zt",
		"zt.exe":             "zt",
		"ZT.EXE":             "zt",
		"zentri":             "zentri",
		"zentri.exe":         "zentri",
		"/opt/zentri/zentri": "zentri",
		"zt-dev":             "zentri",
		"":                   "zentri",
	} {
		if got := commandName(arg0); got != want {
			t.Errorf("commandName(%q) = %q, want %q", arg0, got, want)
		}
	}
}
