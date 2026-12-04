// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"testing"

	"zentri.dev/zentri/server/internal/domain"
)

// A trigger answers every match without a person: a duplicate of open work
// joins it, finished or overlapping work runs anyway (queued, for a
// trigger), and a match with no such choice is skipped. It never escalates
// (ADR-0021).
func TestTriggerResolution(t *testing.T) {
	cases := []struct {
		name     string
		class    domain.IntentClass
		sameUser bool
		window   bool
		want     domain.Resolution
		reason   string
	}{
		{"new", domain.ClassNew, false, false, domain.ResolutionNone, ""},
		{"another user's open work", domain.ClassActiveDuplicate, false, false, domain.ResolutionJoinAsWatcher, ""},
		{"the owner's own open work", domain.ClassActiveDuplicate, true, false, domain.ResolutionMerge, ""},
		{"the owner's own open work, in the window", domain.ClassActiveDuplicate, true, true, domain.ResolutionMerge, ""},
		{"done before", domain.ClassAlreadyDone, false, false, domain.ResolutionRunAnyway, ""},
		{"done in the dedup window", domain.ClassAlreadyDone, false, true, domain.ResolutionNone, ReasonNoTriggerResolution},
		{"partial overlap", domain.ClassPartialOverlap, false, false, domain.ResolutionRunAnyway, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			choices, def := Choices(c.class, c.sameUser, false, c.window, false)
			got, why := TriggerResolution(CheckResult{Classification: c.class, Choices: choices, DefaultChoice: def})
			if got != c.want || why != c.reason {
				t.Fatalf("TriggerResolution = %q, %q; want %q, %q (choices %v)", got, why, c.want, c.reason, choices)
			}
			if got == domain.ResolutionEscalate {
				t.Fatal("a trigger escalated")
			}
		})
	}
}
