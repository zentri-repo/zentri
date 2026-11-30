// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"zentri.dev/zentri/cli/internal/client"
)

// The helpers below serve zt questions, zt decisions, and zt stats.

// resolveID turns arg, a full ID or a unique suffix of one at least 4
// characters long, into a full ID. list gives the IDs a suffix may match,
// and runs only for a suffix.
func resolveID(arg, noun string, list func() ([]string, error)) (string, error) {
	if uuidPattern.MatchString(arg) {
		return arg, nil
	}
	if len(arg) < 4 {
		return "", fmt.Errorf("%q is too short; give at least 4 characters of the %s ID", arg, noun)
	}
	ids, err := list()
	if err != nil {
		return "", err
	}
	want := strings.ToLower(arg)
	var hits []string
	for _, id := range ids {
		if strings.HasSuffix(strings.ToLower(id), want) {
			hits = append(hits, id)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return "", fmt.Errorf("no recent %s in the project ends in %q; give its full ID, or --project for another project", noun, arg)
	}
	return "", fmt.Errorf("%q matches %d %ss; give more of the ID", arg, len(hits), noun)
}

// statusList trims each status and checks it is one of valid.
func statusList(got, valid []string) ([]string, error) {
	out := make([]string, 0, len(got))
	for _, s := range got {
		s = strings.TrimSpace(s)
		if !slices.Contains(valid, s) {
			return nil, fmt.Errorf("--status %q is not one of %s", s, strings.Join(valid, ", "))
		}
		out = append(out, s)
	}
	return out, nil
}

// stamp is the display form of a time.
func stamp(t time.Time) string { return t.Local().Format("Jan 2 15:04") }

// span says a duration in at most two units: 45s, 12m, 3h 5m, 2d 4h.
func span(d time.Duration) string {
	d = max(d, 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
	return fmt.Sprintf("%dd %dh", int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour))
}

// writeBlock prints server text under a label, each line indented and
// cleaned. It prints nothing for empty text.
func writeBlock(w io.Writer, label, text string) {
	text = strings.TrimRight(text, " \t\r\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	fmt.Fprintln(w, label)
	for line := range strings.SplitSeq(text, "\n") {
		fmt.Fprintf(w, "  %s\n", strings.TrimRight(client.Clean(line), " "))
	}
}

// who is the display form of a user.
func who(u client.UserRef) string {
	if u.Handle == "" {
		return "someone"
	}
	return "@" + client.Clean(u.Handle)
}
