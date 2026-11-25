// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"context"
	"math"
	"slices"
	"testing"

	"zentri.dev/zentri/server/internal/domain"
)

func f(x float64) *float64 { return &x }

func TestJudge(t *testing.T) {
	// A band between the partial and duplicate thresholds, which the shipped
	// defaults do not have, so every branch of Judge runs.
	th := Thresholds{DuplicateCosine: 0.88, PartialCosine: 0.72, AreaJaccard: 0.5, DedupWindowMS: 5000, DedupCosine: 0.97}
	for name, tc := range map[string]struct {
		s      Signals
		status domain.IntentStatus
		want   domain.IntentClass
	}{
		"same ticket, low cosine":          {Signals{Cosine: f(0.1), SameTicket: true, Ticket: "LED-1"}, domain.IntentActive, domain.ClassActiveDuplicate},
		"same ticket, done":                {Signals{SameTicket: true, Ticket: "LED-1"}, domain.IntentDone, domain.ClassAlreadyDone},
		"high cosine":                      {Signals{Cosine: f(th.DuplicateCosine)}, domain.IntentQueued, domain.ClassActiveDuplicate},
		"high cosine, done":                {Signals{Cosine: f(0.99)}, domain.IntentDone, domain.ClassAlreadyDone},
		"high cosine, different tickets":   {Signals{Cosine: f(0.99), DifferentTickets: true, Ticket: "A-1", OtherTicket: "A-2"}, domain.IntentActive, domain.ClassPartialOverlap},
		"partial cosine":                   {Signals{Cosine: f(th.PartialCosine)}, domain.IntentActive, domain.ClassPartialOverlap},
		"area overlap":                     {Signals{Cosine: f(0.1), AreaJaccard: th.AreaJaccard, AreaOverlap: []string{"src"}}, domain.IntentDone, domain.ClassPartialOverlap},
		"weak area overlap":                {Signals{Cosine: f(0.1), AreaJaccard: th.AreaJaccard - 0.01}, domain.IntentActive, domain.ClassNew},
		"no vector, no ticket, no area":    {Signals{}, domain.IntentActive, domain.ClassNew},
		"below partial":                    {Signals{Cosine: f(th.PartialCosine - 0.01)}, domain.IntentActive, domain.ClassNew},
		"no vector but same ticket (degr)": {Signals{SameTicket: true, Ticket: "#5"}, domain.IntentActive, domain.ClassActiveDuplicate},
	} {
		v := Judge(tc.s, tc.status, th)
		if v.Class != tc.want {
			t.Errorf("%s: class %s, want %s (reasons %v)", name, v.Class, tc.want, v.Reasons)
		}
		if v.Class != domain.ClassNew && len(v.Reasons) == 0 {
			t.Errorf("%s: no reasons", name)
		}
	}
	if v := Judge(Signals{Cosine: f(0.5), SameTicket: true}, domain.IntentActive, th); v.Score != 1 {
		t.Fatalf("same ticket score %v", v.Score)
	}
}

func TestAreaJaccard(t *testing.T) {
	for _, tc := range []struct {
		a, b []string
		want float64
	}{
		{[]string{"src/a.go"}, []string{"src/a.go"}, 1},
		{[]string{"src"}, []string{"src/a.go", "src/b.go"}, 0.5},
		{[]string{"src/a.go", "web/x.ts"}, []string{"src/a.go"}, 0.5},
		{[]string{"src/a.go"}, []string{"src/ab.go"}, 0},
		{[]string{"srcx"}, []string{"src"}, 0},
		{nil, []string{"src"}, 0},
	} {
		got, _ := areaJaccard(tc.a, tc.b)
		if math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("areaJaccard(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
		if back, _ := areaJaccard(tc.b, tc.a); math.Abs(back-got) > 1e-9 {
			t.Errorf("areaJaccard is not symmetric for %v, %v", tc.a, tc.b)
		}
	}
}

func TestChoices(t *testing.T) {
	r := func(rs ...domain.Resolution) []domain.Resolution { return rs }
	for name, tc := range map[string]struct {
		class                       domain.IntentClass
		sameUser, requester, window bool
		want                        []domain.Resolution
		def                         domain.Resolution
	}{
		"new":                      {domain.ClassNew, false, false, false, r(), ""},
		"own duplicate":            {domain.ClassActiveDuplicate, true, false, false, r("merge", "queue", "run_anyway", "fork"), ""},
		"own duplicate, window":    {domain.ClassActiveDuplicate, true, false, true, r("merge", "queue"), ""},
		"other's duplicate":        {domain.ClassActiveDuplicate, false, false, false, r("join_as_watcher", "escalate"), "join_as_watcher"},
		"done":                     {domain.ClassAlreadyDone, false, false, false, r("run_anyway", "escalate"), ""},
		"done, requester":          {domain.ClassAlreadyDone, false, true, false, r("queue", "escalate"), ""},
		"partial":                  {domain.ClassPartialOverlap, false, false, false, r("run_anyway", "queue"), "run_anyway"},
		"partial, requester":       {domain.ClassPartialOverlap, false, true, false, r("queue"), "queue"},
		"own duplicate, requester": {domain.ClassActiveDuplicate, true, true, false, r("merge", "queue"), ""},
	} {
		got, def := Choices(tc.class, tc.sameUser, tc.requester, tc.window)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: choices %v, want %v", name, got, tc.want)
		}
		gotDef := domain.ResolutionNone
		if def != nil {
			gotDef = *def
		}
		if gotDef != tc.def {
			t.Errorf("%s: default %q, want %q", name, gotDef, tc.def)
		}
	}
}

func TestThresholdsValidate(t *testing.T) {
	if err := DefaultSemantic.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := DefaultHash.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []Thresholds{
		{DuplicateCosine: 0.5, PartialCosine: 0.6, AreaJaccard: 0.5, DedupCosine: 0.9},
		{DuplicateCosine: 1.1, PartialCosine: 0.6, AreaJaccard: 0.5, DedupCosine: 0.9},
		{DuplicateCosine: 0.9, PartialCosine: 0, AreaJaccard: 0.5, DedupCosine: 0.9},
		{DuplicateCosine: 0.9, PartialCosine: 0.6, AreaJaccard: math.NaN(), DedupCosine: 0.9},
		{DuplicateCosine: 0.9, PartialCosine: 0.6, AreaJaccard: 0.5, DedupCosine: 0.9, DedupWindowMS: -1},
		{DuplicateCosine: 0.9, PartialCosine: 0.6, AreaJaccard: 0.5, DedupCosine: 0.9, TicketPatterns: []string{"("}},
	}
	for i, th := range bad {
		if th.Validate() == nil {
			t.Errorf("bad[%d] accepted", i)
		}
	}
}

func TestHashEmbedder(t *testing.T) {
	h := NewHash()
	vs, err := h.Embed(context.Background(), []string{
		"fix csv export date column",
		"fix csv export date column",
		"fixing csv exports date columns",
		"rotate tls certificates staging",
		"",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range vs {
		if len(v) != Dimensions {
			t.Fatalf("vector %d has %d dims", i, len(v))
		}
		var n float64
		for _, x := range v {
			n += float64(x) * float64(x)
		}
		if math.Abs(n-1) > 1e-5 {
			t.Fatalf("vector %d has norm %v", i, n)
		}
	}
	if c := cosine(vs[0], vs[1]); c < 0.9999 {
		t.Fatalf("identical text cosine %v", c)
	}
	if c := cosine(vs[0], vs[2]); c < 0.99 {
		t.Fatalf("stemmed text cosine %v", c)
	}
	if c := cosine(vs[0], vs[3]); c > 0.3 {
		t.Fatalf("unrelated text cosine %v", c)
	}
	if h.Model() != HashModel {
		t.Fatal(h.Model())
	}
}
