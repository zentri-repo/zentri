// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/domain"
)

func TestCanonicalJSONSortsKeysAndKeepsNumbers(t *testing.T) {
	got, err := canonicalJSON([]byte(`{ "b": [3, {"z": 1, "a": "x<y"}], "a": 12345678901234567890 }`))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a":12345678901234567890,"b":[3,{"a":"x<y","z":1}]}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func sampleRow(t *testing.T) Row {
	t.Helper()
	id := uuid.MustParse("01900000-0000-7000-8000-000000000001")
	detail, err := canonicalValue(map[string]any{"paths": []string{"a.go", "b.go"}, "count": 2})
	if err != nil {
		t.Fatal(err)
	}
	return Row{
		Seq: 1, At: time.Date(2026, 11, 24, 9, 30, 0, 123456000, time.UTC),
		ActorKind: domain.ActorSession, ActorID: &id, Action: "claim.request",
		TargetKind: "session", TargetID: id.String(), Detail: detail, PrevHash: genesis,
	}
}

// The canonical form is part of the on-disk format. Changing it breaks every
// existing chain, so this test pins the hash. The same value comes from
// Python's json.dumps(doc, sort_keys=True, separators=(",", ":"),
// ensure_ascii=False), so an outside verifier can reproduce it.
func TestHashRowIsStable(t *testing.T) {
	h, err := HashRow(sampleRow(t))
	if err != nil {
		t.Fatal(err)
	}
	const want = "40b5ac8fc787452666d2ee52275920a8d0d69e71680c52fedad8a16473b05b2d"
	if got := hex.EncodeToString(h); got != want {
		t.Fatalf("hash = %s, want %s", got, want)
	}
}

func TestChainDetectsEachKindOfDamage(t *testing.T) {
	build := func() []Row {
		var rows []Row
		prev := genesis
		for i := int64(1); i <= 3; i++ {
			r := sampleRow(t)
			r.Seq, r.PrevHash = i, prev
			h, err := HashRow(r)
			if err != nil {
				t.Fatal(err)
			}
			r.Hash = h
			rows = append(rows, r)
			prev = h
		}
		return rows
	}
	walk := func(rows []Row) Report {
		c := newChain()
		for _, r := range rows {
			if !c.check(r) {
				break
			}
		}
		return c.report
	}

	if rep := walk(build()); !rep.OK() || rep.Rows != 3 {
		t.Fatalf("intact chain: %+v", rep)
	}

	cases := map[string]struct {
		damage func([]Row) []Row
		broken int64
		reason string
	}{
		"edited detail": {func(r []Row) []Row { r[1].Detail = json.RawMessage(`{"count":3}`); return r }, 2, "hash does not match"},
		"edited actor":  {func(r []Row) []Row { r[1].ActorKind = domain.ActorAdmin; return r }, 2, "hash does not match"},
		"edited time":   {func(r []Row) []Row { r[2].At = r[2].At.Add(time.Microsecond); return r }, 3, "hash does not match"},
		"rehashed row": {func(r []Row) []Row {
			r[1].Action = "forged"
			r[1].Hash, _ = HashRow(r[1])
			return r
		}, 3, "prev_hash does not match"},
		"deleted row":  {func(r []Row) []Row { return append(r[:1], r[2:]...) }, 2, "rows are missing"},
		"swapped rows": {func(r []Row) []Row { r[1], r[2] = r[2], r[1]; return r }, 2, "rows are missing"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			rep := walk(c.damage(build()))
			if rep.OK() || rep.BrokenSeq != c.broken || !strings.Contains(rep.Reason, c.reason) {
				t.Fatalf("report = %+v, want broken seq %d with %q", rep, c.broken, c.reason)
			}
		})
	}
}
