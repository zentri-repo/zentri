// SPDX-License-Identifier: Apache-2.0

// Package retro builds the digest of a finished session that an opt-in
// retro run reads to propose skill changes (ADR-0023, E2). Build is pure:
// it only bounds and orders the facts Load read.
package retro

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Digest limits.
const (
	// MaxText is the most bytes one text field of an item keeps.
	MaxText = 1000
	// MaxDigest is the most bytes the digest takes as JSON.
	MaxDigest = 16 << 10
	// maxPaths is the most paths one item, or the files touched, lists.
	maxPaths = 50
)

// Item kinds. Each is one signal.
const (
	KindQuestion      = "question"
	KindClaimConflict = "claim_conflict"
	KindUnclaimedEdit = "unclaimed_edit"
	KindFailedCheck   = "failed_check"
)

// Item is one signal of the session, oldest first in a Digest.
type Item struct {
	Kind string    `json:"kind"`
	At   time.Time `json:"at"`
	// Text is a question's text.
	Text string `json:"text,omitempty"`
	// Answer is a question's answer, if it has one.
	Answer string `json:"answer,omitempty"`
	// Repeat marks a question answered by reuse: it was asked before.
	Repeat bool `json:"repeat,omitempty"`
	// Paths are the paths a claim conflict or an unclaimed edit named.
	Paths []string `json:"paths,omitempty"`
	// Holder is the handle of whoever held a conflicting claim.
	Holder string `json:"holder,omitempty"`
	// Rules are the rules a failed merge check named.
	Rules []string `json:"rules,omitempty"`
}

// Counts are the session's signals by kind, counted before any is dropped.
type Counts struct {
	Questions       int `json:"questions"`
	RepeatQuestions int `json:"repeat_questions"`
	ClaimConflicts  int `json:"claim_conflicts"`
	UnclaimedEdits  int `json:"unclaimed_edits"`
	FailedChecks    int `json:"failed_checks"`
}

// Total is the number of signals. A repeat question is one question.
func (c Counts) Total() int {
	return c.Questions + c.ClaimConflicts + c.UnclaimedEdits + c.FailedChecks
}

// Facts are what Load reads about one session.
type Facts struct {
	SessionID     uuid.UUID
	ProjectID     uuid.UUID
	Outcome       string
	SkillsVersion *string
	Snapshots     int
	// Files are the paths of the session's latest snapshot.
	Files []string
	Items []Item
}

// Digest is a bounded summary of a session's signals. It carries no diff
// and no file contents.
type Digest struct {
	SessionID     uuid.UUID `json:"session_id"`
	ProjectID     uuid.UUID `json:"project_id"`
	Outcome       string    `json:"outcome"`
	SkillsVersion *string   `json:"skills_version"`
	Signals       Counts    `json:"signals"`
	Snapshots     int       `json:"snapshots"`
	FilesTouched  []string  `json:"files_touched"`
	// FilesDropped counts the touched files left out to fit the limit.
	FilesDropped int    `json:"files_dropped"`
	Items        []Item `json:"items"`
	// Dropped counts the oldest items left out to fit the limit.
	Dropped int `json:"dropped"`
}

// Count counts items by kind.
func Count(items []Item) Counts {
	var c Counts
	for _, it := range items {
		switch it.Kind {
		case KindQuestion:
			c.Questions++
			if it.Repeat {
				c.RepeatQuestions++
			}
		case KindClaimConflict:
			c.ClaimConflicts++
		case KindUnclaimedEdit:
			c.UnclaimedEdits++
		case KindFailedCheck:
			c.FailedChecks++
		}
	}
	return c
}

// Build bounds f to at most limit bytes of JSON. Each text field keeps
// MaxText bytes and each list maxPaths entries. Items are sorted oldest
// first; while the digest is too big, the oldest item goes, then the last
// touched file. Dropped and FilesDropped say how many went.
func Build(f Facts, limit int) Digest {
	d := Digest{SessionID: f.SessionID, ProjectID: f.ProjectID, Outcome: clip(f.Outcome, 64),
		SkillsVersion: f.SkillsVersion, Signals: Count(f.Items), Snapshots: f.Snapshots,
		FilesTouched: []string{}, Items: []Item{}}
	for _, p := range f.Files {
		if len(d.FilesTouched) == maxPaths {
			d.FilesDropped++
			continue
		}
		d.FilesTouched = append(d.FilesTouched, clip(p, MaxText))
	}
	for _, it := range f.Items {
		it.Text, it.Answer, it.Holder = clip(it.Text, MaxText), clip(it.Answer, MaxText), clip(it.Holder, MaxText)
		it.Paths, it.Rules = clipAll(it.Paths), clipAll(it.Rules)
		d.Items = append(d.Items, it)
	}
	slices.SortStableFunc(d.Items, func(a, b Item) int { return cmp.Compare(a.At.UnixNano(), b.At.UnixNano()) })
	size := Size(d)
	for size > limit && len(d.Items) > 0 {
		size -= itemSize(d.Items[0])
		d.Items = d.Items[1:]
		d.Dropped++
		size += digits(d.Dropped) - digits(d.Dropped-1)
	}
	for size > limit && len(d.FilesTouched) > 0 {
		d.FilesTouched = d.FilesTouched[:len(d.FilesTouched)-1]
		d.FilesDropped++
		size = Size(d)
	}
	return d
}

// Size is the length of d as JSON.
func Size(d Digest) int {
	b, _ := json.Marshal(d)
	return len(b)
}

// itemSize is what an item adds to a list of items: itself and a comma.
func itemSize(it Item) int {
	b, _ := json.Marshal(it)
	return len(b) + 1
}

func digits(n int) int {
	d := 1
	for ; n >= 10; n /= 10 {
		d++
	}
	return d
}

func clipAll(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(list), maxPaths))
	for _, s := range list[:min(len(list), maxPaths)] {
		out = append(out, clip(s, MaxText))
	}
	return out
}

// clip keeps at most n bytes of s, cut on a rune boundary, and makes it
// valid UTF-8.
func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "�")
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
