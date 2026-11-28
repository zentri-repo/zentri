// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/server/internal/domain"
)

func f(x float64) *float64 { return &x }

// A task that only names a stored task's ticket in passing shares no ticket
// with it, so the ticket cannot make it a duplicate, and a stored task with
// another ticket is not a different ticket either. The task that is about
// the ticket still matches it. A weak ticket only ever matches.
func TestPassingTicketGivesNoTicketSignal(t *testing.T) {
	stored, other := "LED-88", "LED-90"
	th := DefaultsFor("")
	for _, tc := range []struct {
		prompt string
		// same against LED-88, different against LED-90
		same, different bool
	}{
		{"Add webhook retries like we did in LED-88", false, false},
		{"LED-88 already added retries for emails, do the same for webhooks", false, false},
		{"Pick up LED-88", true, true},
		{"Pick up led-88", true, false},
	} {
		in := Heuristic(tc.prompt, defaults(t), paths.Options{})
		s := signalsFor(in, f(0.1), &stored, nil)
		if s.SameTicket != tc.same || s.DifferentTickets {
			t.Errorf("%q: same %v different %v, want same %v", tc.prompt, s.SameTicket, s.DifferentTickets, tc.same)
		}
		want := domain.ClassNew
		if tc.same {
			want = domain.ClassActiveDuplicate
		}
		if v := Judge(s, domain.IntentActive, th); v.Class != want {
			t.Errorf("%q: class %s, want %s", tc.prompt, v.Class, want)
		}
		if s := signalsFor(in, f(0.1), &other, nil); s.SameTicket || s.DifferentTickets != tc.different {
			t.Errorf("%q against %s: same %v different %v", tc.prompt, other, s.SameTicket, s.DifferentTickets)
		}
	}
}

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
		class                               domain.IntentClass
		sameUser, requester, window, judged bool
		want                                []domain.Resolution
		def                                 domain.Resolution
	}{
		"new":                      {domain.ClassNew, false, false, false, false, r(), ""},
		"own duplicate":            {domain.ClassActiveDuplicate, true, false, false, false, r("merge", "queue", "run_anyway", "fork"), ""},
		"own duplicate, window":    {domain.ClassActiveDuplicate, true, false, true, false, r("merge", "queue"), ""},
		"other's duplicate":        {domain.ClassActiveDuplicate, false, false, false, false, r("join_as_watcher", "escalate"), "join_as_watcher"},
		"done":                     {domain.ClassAlreadyDone, false, false, false, false, r("run_anyway", "escalate"), ""},
		"done, requester":          {domain.ClassAlreadyDone, false, true, false, false, r("queue", "escalate"), ""},
		"partial":                  {domain.ClassPartialOverlap, false, false, false, false, r("run_anyway", "queue"), "run_anyway"},
		"partial, requester":       {domain.ClassPartialOverlap, false, true, false, false, r("queue"), "queue"},
		"own duplicate, requester": {domain.ClassActiveDuplicate, true, true, false, false, r("merge", "queue"), ""},
		"other's judged duplicate": {domain.ClassActiveDuplicate, false, false, false, true, r("join_as_watcher", "escalate", "run_anyway"), ""},
		"judged, requester":        {domain.ClassActiveDuplicate, false, true, false, true, r("join_as_watcher", "escalate", "queue"), ""},
		"own judged duplicate":     {domain.ClassActiveDuplicate, true, false, false, true, r("merge", "queue", "run_anyway", "fork"), ""},
	} {
		got, def := Choices(tc.class, tc.sameUser, tc.requester, tc.window, tc.judged)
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
	good := Thresholds{DuplicateCosine: 0.9, PartialCosine: 0.6, AreaJaccard: 0.5, DedupCosine: 0.9, JudgeCosine: 0.7}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []func(*Thresholds){
		func(t *Thresholds) { t.PartialCosine = 0.95 },
		func(t *Thresholds) { t.DuplicateCosine = 1.1 },
		func(t *Thresholds) { t.PartialCosine = 0 },
		func(t *Thresholds) { t.AreaJaccard = math.NaN() },
		func(t *Thresholds) { t.DedupWindowMS = -1 },
		func(t *Thresholds) { t.TicketPatterns = []string{"("} },
		func(t *Thresholds) { t.JudgeCosine = 0 },
		func(t *Thresholds) { t.JudgeCosine = 1.01 },
	}
	for i, change := range bad {
		th := good
		change(&th)
		if th.Validate() == nil {
			t.Errorf("bad[%d] accepted", i)
		}
	}
}

func TestFuse(t *testing.T) {
	th := Thresholds{DuplicateCosine: 0.95, PartialCosine: 0.95, AreaJaccard: 0.5, DedupWindowMS: 5000, DedupCosine: 0.97, JudgeCosine: 0.7}
	for name, tc := range map[string]struct {
		s      Signals
		status domain.IntentStatus
		rel    Relation
		want   domain.IntentClass
	}{
		"same, active":                     {Signals{Cosine: f(0.8)}, domain.IntentActive, RelationSame, domain.ClassActiveDuplicate},
		"same, queued":                     {Signals{Cosine: f(0.8)}, domain.IntentQueued, RelationSame, domain.ClassActiveDuplicate},
		"same, done":                       {Signals{Cosine: f(0.7)}, domain.IntentDone, RelationSame, domain.ClassAlreadyDone},
		"overlap":                          {Signals{Cosine: f(0.8)}, domain.IntentActive, RelationOverlap, domain.ClassPartialOverlap},
		"different":                        {Signals{Cosine: f(0.8)}, domain.IntentActive, RelationDifferent, domain.ClassNew},
		"different, shared areas":          {Signals{Cosine: f(0.9), AreaJaccard: 0.5, AreaOverlap: []string{"src"}}, domain.IntentDone, RelationDifferent, domain.ClassPartialOverlap},
		"same just below duplicate cosine": {Signals{Cosine: f(0.949)}, domain.IntentActive, RelationSame, domain.ClassActiveDuplicate},
		// Outside the judge's band the thresholds decide alone. A near copy
		// stays a duplicate whatever the judge says.
		"same below judge cosine":          {Signals{Cosine: f(0.69)}, domain.IntentActive, RelationSame, domain.ClassNew},
		"different at duplicate cosine":    {Signals{Cosine: f(0.95)}, domain.IntentActive, RelationDifferent, domain.ClassActiveDuplicate},
		"different above duplicate cosine": {Signals{Cosine: f(0.99)}, domain.IntentDone, RelationDifferent, domain.ClassAlreadyDone},
		"overlap above duplicate cosine":   {Signals{Cosine: f(0.99)}, domain.IntentActive, RelationOverlap, domain.ClassActiveDuplicate},
		"no vector":                        {Signals{AreaJaccard: 0.6, AreaOverlap: []string{"src"}}, domain.IntentActive, RelationSame, domain.ClassPartialOverlap},
		"no relation":                      {Signals{Cosine: f(0.99)}, domain.IntentActive, RelationNone, domain.ClassActiveDuplicate},
		// Tickets bound the judge: neither a model nor a prompt can talk a
		// shared ticket out of a duplicate or two tickets into one.
		"same ticket, judge says different":  {Signals{Cosine: f(0.9), SameTicket: true, Ticket: "A-1"}, domain.IntentActive, RelationDifferent, domain.ClassActiveDuplicate},
		"different tickets, judge says same": {Signals{Cosine: f(0.99), DifferentTickets: true, Ticket: "A-1", OtherTicket: "A-2"}, domain.IntentActive, RelationSame, domain.ClassPartialOverlap},
	} {
		base := Judge(tc.s, tc.status, th)
		v := Fuse(base, tc.s, tc.status, tc.rel, th)
		if v.Class != tc.want {
			t.Errorf("%s: class %s, want %s", name, v.Class, tc.want)
		}
		if got := classifyFused(tc.s, tc.status, tc.rel, th); got != v.Class {
			t.Errorf("%s: classifyFused %s, Fuse %s", name, got, v.Class)
		}
		judged := tc.rel != RelationNone && Judgeable(tc.s, th)
		if judged && !slices.ContainsFunc(v.Reasons, func(r string) bool { return strings.HasPrefix(r, "the judge model reads") }) {
			t.Errorf("%s: reasons %v lack the judge's", name, v.Reasons)
		}
		if !judged && !slices.Equal(v.Reasons, base.Reasons) {
			t.Errorf("%s: reasons changed without a judgement: %v", name, v.Reasons)
		}
		if v.Score != base.Score {
			t.Errorf("%s: score %v, want the threshold score %v", name, v.Score, base.Score)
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
