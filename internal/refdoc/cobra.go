// SPDX-License-Identifier: Apache-2.0

package refdoc

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Commands renders every visible command under root, depth first: its help,
// usage lines, aliases, examples, and its own and inherited flags. It leaves
// out hidden commands and flags, and the help flag, which every command has.
// Like cobra at run time, it first adds the help flag to every command and
// the version flag to root when root has a version.
func Commands(root *cobra.Command) string {
	if root.Version != "" {
		root.InitDefaultVersionFlag()
	}
	var b strings.Builder
	var walk func(c *cobra.Command, depth int)
	walk = func(c *cobra.Command, depth int) {
		c.InitDefaultHelpFlag()
		command(&b, c, depth)
		for _, sub := range c.Commands() {
			if sub.IsAvailableCommand() {
				walk(sub, min(depth+1, 3))
			}
		}
	}
	walk(root, 1)
	return b.String()
}

func command(b *strings.Builder, c *cobra.Command, depth int) {
	fmt.Fprintf(b, "%s %s\n\n", strings.Repeat("#", max(depth, 2)), c.CommandPath())
	if c.Short != "" {
		fmt.Fprintf(b, "%s\n\n", sentence(Text(c.Short)))
	}
	// Long help often opens with the short help; say it once.
	long := strings.TrimSpace(c.Long)
	first, rest, _ := strings.Cut(long, "\n\n")
	if strings.TrimSuffix(first, ".") == strings.TrimSuffix(c.Short, ".") {
		long = strings.TrimSpace(rest)
	}
	b.WriteString(Blocks(long))
	var usage []string
	if c.Runnable() {
		usage = append(usage, c.UseLine())
	}
	if c.HasAvailableSubCommands() {
		usage = append(usage, c.CommandPath()+" [command]")
	}
	fmt.Fprintf(b, "```text\n%s\n```\n\n", strings.Join(usage, "\n"))
	if len(c.Aliases) > 0 {
		aliases := make([]string, len(c.Aliases))
		for i, a := range c.Aliases {
			aliases[i] = Code(a)
		}
		fmt.Fprintf(b, "Aliases: %s.\n\n", strings.Join(aliases, ", "))
	}
	if ex := strings.TrimRight(c.Example, "\n "); ex != "" {
		fmt.Fprintf(b, "Examples:\n\n```text\n%s\n```\n\n", ex)
	}
	if t := flags(c.LocalFlags()); t != "" {
		fmt.Fprintf(b, "Flags:\n\n%s\n", t)
	}
	if t := flags(c.InheritedFlags()); t != "" {
		fmt.Fprintf(b, "Inherited flags:\n\n%s\n", t)
	}
}

// sentence ends s with a full stop.
func sentence(s string) string {
	if strings.HasSuffix(s, ".") || strings.HasSuffix(s, "?") {
		return s
	}
	return s + "."
}

func flags(fs *pflag.FlagSet) string {
	var rows [][]string
	fs.VisitAll(func(f *pflag.Flag) { // VisitAll sorts by name
		if f.Hidden || f.Deprecated != "" || f.Name == "help" {
			return
		}
		name := "--" + f.Name
		if f.Shorthand != "" && f.ShorthandDeprecated == "" {
			name = "-" + f.Shorthand + ", " + name
		}
		_, usage := pflag.UnquoteUsage(f)
		def := f.DefValue
		if def == "[]" {
			def = ""
		}
		rows = append(rows, []string{Code(name), Code(f.Value.Type()), Code(def), Cell(usage)})
	})
	if len(rows) == 0 {
		return ""
	}
	return Table([]string{"Flag", "Type", "Default", "Description"}, rows)
}

// Blocks renders help text by its blank-line blocks. A block with an
// indented line keeps its layout in a text fence; the others are prose.
func Blocks(s string) string {
	var b strings.Builder
	for _, block := range strings.Split(strings.TrimSpace(s), "\n\n") {
		block = strings.Trim(block, "\n")
		if block == "" {
			continue
		}
		indented := false
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				indented = true
			}
		}
		if indented {
			fmt.Fprintf(&b, "```text\n%s\n```\n\n", block)
			continue
		}
		fmt.Fprintf(&b, "%s\n\n", Text(block))
	}
	return b.String()
}
