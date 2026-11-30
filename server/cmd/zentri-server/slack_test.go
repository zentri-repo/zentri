// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"
	"time"

	"zentri.dev/zentri/server/internal/slack"
)

func TestSlackRetryBaseReadsAPositiveDuration(t *testing.T) {
	for v, want := range map[string]time.Duration{
		"":      slack.DefaultRetryBase,
		"30s":   30 * time.Second,
		"250ms": 250 * time.Millisecond,
	} {
		got, err := slackRetryBase(func(string) string { return v })
		if err != nil || got != want {
			t.Errorf("slackRetryBase(%q) = %v, %v; want %v", v, got, err, want)
		}
	}
	for _, v := range []string{"10", "soon", "0s", "-5s"} {
		if got, err := slackRetryBase(func(string) string { return v }); err == nil {
			t.Errorf("slackRetryBase(%q) = %v, want an error", v, got)
		}
	}
}
