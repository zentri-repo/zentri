// SPDX-License-Identifier: Apache-2.0

package triggers

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed five-field cron expression, read in UTC:
// minute, hour, day of month, month, day of week. Each field takes *, a
// number, a range a-b, a step */n or a-b/n, or a comma list of those. Day
// of week counts Sunday as 0, and 7 also means Sunday. As in cron, when both
// day fields are restricted a time matches either of them. There are no
// names, seconds, or @ shorthands.
type Schedule struct {
	minute, hour, dom, month, dow uint64
	domStar, dowStar              bool
}

type field struct {
	name     string
	min, max int
}

var fields = [5]field{
	{"minute", 0, 59},
	{"hour", 0, 23},
	{"day of month", 1, 31},
	{"month", 1, 12},
	{"day of week", 0, 7},
}

// maxScheduleBytes bounds the expression a lead may send.
const maxScheduleBytes = 100

// ParseSchedule parses a cron expression, and refuses one that never fires,
// such as 0 0 30 2 *.
func ParseSchedule(expr string) (Schedule, error) {
	if len(expr) > maxScheduleBytes {
		return Schedule{}, fmt.Errorf("schedule is longer than %d bytes", maxScheduleBytes)
	}
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return Schedule{}, errors.New("schedule must have 5 fields: minute hour day-of-month month day-of-week")
	}
	var bits [5]uint64
	for i, p := range parts {
		b, err := parseField(p, fields[i])
		if err != nil {
			return Schedule{}, err
		}
		bits[i] = b
	}
	if bits[4]&(1<<7) != 0 {
		bits[4] |= 1 // 7 is Sunday too.
	}
	s := Schedule{minute: bits[0], hour: bits[1], dom: bits[2], month: bits[3], dow: bits[4] &^ (1 << 7),
		domStar: parts[2] == "*", dowStar: parts[4] == "*"}
	if _, ok := s.Next(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)); !ok {
		return Schedule{}, errors.New("schedule never fires")
	}
	return s, nil
}

func parseField(s string, f field) (uint64, error) {
	var out uint64
	for item := range strings.SplitSeq(s, ",") {
		lo, hi, step := f.min, f.max, 1
		rng, stepText, hasStep := strings.Cut(item, "/")
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 || n > f.max {
				return 0, fmt.Errorf("%s: bad step %q", f.name, stepText)
			}
			step = n
		}
		if rng != "*" {
			a, b, isRange := strings.Cut(rng, "-")
			var err error
			if lo, err = bound(a, f); err != nil {
				return 0, err
			}
			hi = lo
			if isRange {
				if hi, err = bound(b, f); err != nil {
					return 0, err
				}
			} else if hasStep {
				hi = f.max // 5/15 means 5-max/15, as in cron.
			}
			if lo > hi {
				return 0, fmt.Errorf("%s: range %q runs backwards", f.name, rng)
			}
		}
		for v := lo; v <= hi; v += step {
			out |= 1 << uint(v)
		}
	}
	return out, nil
}

func bound(s string, f field) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < f.min || n > f.max {
		return 0, fmt.Errorf("%s: %q is not a number from %d to %d", f.name, s, f.min, f.max)
	}
	return n, nil
}

func has(bits uint64, v int) bool { return bits&(1<<uint(v)) != 0 }

func (s Schedule) dayMatches(t time.Time) bool {
	dom, dow := has(s.dom, t.Day()), has(s.dow, int(t.Weekday()))
	switch {
	case s.domStar && s.dowStar:
		return true
	case s.domStar:
		return dow
	case s.dowStar:
		return dom
	}
	return dom || dow
}

// nextSearchYears bounds Next. Every schedule that ever fires does so within
// eight years (29 February repeats at worst after eight).
const nextSearchYears = 9

// Next returns the first matching minute strictly after t, in UTC. It is
// false only for a schedule that never fires.
func (s Schedule) Next(t time.Time) (time.Time, bool) {
	t = t.UTC().Truncate(time.Minute).Add(time.Minute)
	end := t.AddDate(nextSearchYears, 0, 0)
	for t.Before(end) {
		switch {
		case !has(s.month, int(t.Month())):
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		case !s.dayMatches(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
		case !has(s.hour, t.Hour()):
			t = t.Truncate(time.Hour).Add(time.Hour)
		case !has(s.minute, t.Minute()):
			t = t.Add(time.Minute)
		default:
			return t, true
		}
	}
	return time.Time{}, false
}
