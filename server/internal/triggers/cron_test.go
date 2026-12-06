// SPDX-License-Identifier: Apache-2.0

package triggers

import (
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestScheduleNext(t *testing.T) {
	cases := []struct {
		expr, from, want string
	}{
		{"* * * * *", "2026-12-04 10:00", "2026-12-04 10:01"},
		{"0 2 * * *", "2026-12-04 10:00", "2026-12-05 02:00"},
		{"0 2 * * *", "2026-12-04 01:59", "2026-12-04 02:00"},
		{"*/15 * * * *", "2026-12-04 10:07", "2026-12-04 10:15"},
		{"5/20 * * * *", "2026-12-04 10:26", "2026-12-04 10:45"},
		{"30 9 * * 1-5", "2026-12-04 10:00", "2026-12-07 09:30"}, // Friday to Monday.
		{"0 0 * * 7", "2026-12-04 10:00", "2026-12-06 00:00"},    // 7 is Sunday.
		{"0 0 1 * *", "2026-12-04 10:00", "2027-01-01 00:00"},
		{"0 0 29 2 *", "2026-12-04 10:00", "2028-02-29 00:00"},
		{"0 0 31 * *", "2027-04-01 00:00", "2027-05-31 00:00"},
		// Both day fields restricted: either one matches, as in cron.
		{"0 0 13 * 5", "2026-12-04 10:00", "2026-12-11 00:00"},
		{"0,30 8-9 * * *", "2026-12-04 09:30", "2026-12-05 08:00"},
		// Next is strictly after, at minute precision.
		{"0 2 * * *", "2026-12-04 02:00", "2026-12-05 02:00"},
	}
	for _, c := range cases {
		s, err := ParseSchedule(c.expr)
		if err != nil {
			t.Fatalf("%q: %v", c.expr, err)
		}
		got, ok := s.Next(at(c.from).Add(17 * time.Second))
		if !ok || !got.Equal(at(c.want)) {
			t.Errorf("%q from %s = %v, %v; want %s", c.expr, c.from, got, ok, c.want)
		}
	}
}

func TestParseScheduleRefuses(t *testing.T) {
	for _, expr := range []string{
		"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8",
		"5-1 * * * *", "*/0 * * * *", "a * * * *", "@daily", "0 0 30 2 *", "0 0 31 4,6,9,11 *",
		"-1 * * * *", "1- * * * *",
	} {
		if _, err := ParseSchedule(expr); err == nil {
			t.Errorf("%q parsed", expr)
		}
	}
}
