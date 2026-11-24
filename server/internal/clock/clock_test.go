// SPDX-License-Identifier: Apache-2.0

package clock

import (
	"testing"
	"time"
)

func TestRealIsUTCMicroseconds(t *testing.T) {
	now := Real{}.Now()
	if now.Location() != time.UTC {
		t.Fatalf("location = %v, want UTC", now.Location())
	}
	if now.Nanosecond()%1000 != 0 {
		t.Fatalf("now %v has sub-microsecond precision", now)
	}
}

func TestFakeAdvance(t *testing.T) {
	start := time.Date(2026, 11, 24, 9, 0, 0, 1234567, time.UTC)
	f := NewFake(start)
	if got, want := f.Now(), start.Truncate(time.Microsecond); !got.Equal(want) {
		t.Fatalf("Now = %v, want %v", got, want)
	}
	f.Advance(31 * time.Minute)
	if got, want := f.Now().Sub(start.Truncate(time.Microsecond)), 31*time.Minute; got != want {
		t.Fatalf("advanced %v, want %v", got, want)
	}
}
