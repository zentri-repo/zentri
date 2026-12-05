// SPDX-License-Identifier: Apache-2.0

// Package mergecheck decides whether a pull request may merge, from the
// claims, sessions, and intents the coordinator holds (ADR-0008). The
// caller sends the branch and the changed files, and the coordinator
// recomputes everything else from its own state.
//
// Decide is pure. Service loads the rows it reads.
package mergecheck

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/server/internal/domain"
)

// Limits on a request and a verdict.
const (
	// MaxFiles is GitHub's cap on the files it lists for a pull request.
	MaxFiles = 3000
	// MaxPathBytes bounds one changed path.
	MaxPathBytes = 4096
	// MaxRefBytes bounds head_ref and base_ref.
	MaxRefBytes = 255
	// MaxFindings bounds the findings a verdict lists. FindingsOmitted
	// counts the rest.
	MaxFindings = 100
	// MaxSummaryBytes bounds the summary, below GitHub's limit of 65535
	// characters on a check run summary.
	MaxSummaryBytes = 60000
)

// Request is a merge check as the caller sent it. Every field is untrusted.
type Request struct {
	// HeadRef is the pull request's branch. A leading refs/heads/ is
	// dropped.
	HeadRef string `json:"head_ref"`
	// HeadSHA is the commit the check is for. The check only echoes it.
	HeadSHA string `json:"head_sha"`
	// BaseRef is the branch the pull request merges into.
	BaseRef string `json:"base_ref"`
	// PullRequest is the pull request's number.
	PullRequest int64 `json:"pull_request"`
	// Files are the changed paths, relative to the repository root. A
	// rename lists both its old and its new path.
	Files []string `json:"files"`
}

var shaFormat = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// Validate checks the request's shape. Its errors name the field that
// failed and never echo the value.
func (r Request) Validate() error {
	if err := checkRef(r.HeadRef); err != nil {
		return fmt.Errorf("head_ref: %w", err)
	}
	if err := checkRef(r.BaseRef); err != nil {
		return fmt.Errorf("base_ref: %w", err)
	}
	if err := CheckSHA(r.HeadSHA); err != nil {
		return fmt.Errorf("head_sha: %w", err)
	}
	if r.PullRequest < 1 {
		return errors.New("pull_request: want a pull request number")
	}
	if r.Files == nil {
		return errors.New("files: required")
	}
	if len(r.Files) > MaxFiles {
		return fmt.Errorf("files: at most %d", MaxFiles)
	}
	for i, p := range r.Files {
		if err := checkPath(p); err != nil {
			return fmt.Errorf("files[%d]: %w", i, err)
		}
	}
	return nil
}

// CheckSHA accepts a full commit ID, SHA-1 or SHA-256, in lowercase hex.
func CheckSHA(sha string) error {
	if !shaFormat.MatchString(sha) {
		return errors.New("want 40 or 64 lowercase hex digits")
	}
	return nil
}

// checkRef accepts a branch name that git check-ref-format --branch would
// accept, within MaxRefBytes.
func checkRef(s string) error {
	switch {
	case s == "":
		return errors.New("required")
	case len(s) > MaxRefBytes:
		return fmt.Errorf("at most %d bytes", MaxRefBytes)
	case !utf8.ValidString(s):
		return errors.New("not valid UTF-8")
	case strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }):
		return errors.New("has a control or space character")
	case strings.ContainsAny(s, `~^:?*[\`), strings.Contains(s, ".."), strings.Contains(s, "@{"), s == "@":
		return errors.New("is not a valid branch name")
	case strings.HasPrefix(s, "-"), strings.HasSuffix(s, "."):
		return errors.New("is not a valid branch name")
	}
	for seg := range strings.SplitSeq(s, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return errors.New("is not a valid branch name")
		}
	}
	return nil
}

// checkPath accepts a relative path of valid UTF-8 without control
// characters, within MaxPathBytes, whose segments are neither empty nor
// "." nor "..". Backslashes count as separators too, since paths.Normalize
// reads them as one.
func checkPath(p string) error {
	switch {
	case p == "":
		return errors.New("empty path")
	case len(p) > MaxPathBytes:
		return fmt.Errorf("path longer than %d bytes", MaxPathBytes)
	case !utf8.ValidString(p):
		return errors.New("path is not valid UTF-8")
	case strings.ContainsFunc(p, unicode.IsControl):
		return errors.New("path has a control character")
	}
	for seg := range strings.SplitSeq(strings.ReplaceAll(p, `\`, "/"), "/") {
		switch seg {
		case "":
			return errors.New("path is absolute or has an empty segment")
		case ".", "..":
			return errors.New(`path has a "." or ".." segment`)
		}
	}
	return nil
}

// Branch is what a head_ref says about the session behind it.
type Branch struct {
	Ref string
	// Session reports that the ref is in the launcher's zentri/ namespace.
	// Only the check of a session branch looks for unclaimed files and
	// duplicates.
	Session bool
	// Suffix is the last eight hex digits of the session's ID. It is empty
	// when a zentri/ ref does not have the launcher's shape.
	Suffix string
}

// sessionBranch is the launcher's branch shape, zentri/<slug>-<id8>. The
// slug is lowercase letters, digits, and single dashes (pkg/launcher).
var sessionBranch = regexp.MustCompile(`^zentri/[a-z0-9]+(?:-[a-z0-9]+)*-([0-9a-f]{8})$`)

// ParseBranch reads a head_ref. A leading refs/heads/ is dropped, so a full
// ref cannot pass a session branch off as a human one. A ref under zentri/
// is a session branch even when it does not parse, so a malformed one
// fails the check instead of passing as a human branch.
func ParseBranch(ref string) Branch {
	name := strings.TrimPrefix(ref, "refs/heads/")
	b := Branch{Ref: ref, Session: strings.HasPrefix(name, "zentri/")}
	if m := sessionBranch.FindStringSubmatch(name); m != nil {
		b.Suffix = m[1]
	}
	return b
}

// File is one changed path.
type File struct {
	// Path is the path as the caller sent it, for the summary.
	Path string
	// Key is the path normalized for the project, as claims store it. It
	// is empty when the path cannot be normalized, so no claim can name it.
	Key string
}

// NormalizeFiles normalizes validated paths for a project and drops the
// ones that normalize to a path seen earlier.
func NormalizeFiles(raw []string, caseInsensitive bool) []File {
	out := make([]File, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, p := range raw {
		key, err := paths.Normalize(p, paths.Options{CaseInsensitive: caseInsensitive})
		if err != nil {
			key = ""
		}
		id := "key:" + key
		if key == "" {
			id = "raw:" + p
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, File{Path: p, Key: key})
	}
	return out
}

// Session is a project session whose ID ends in the branch's suffix.
type Session struct {
	ID         uuid.UUID
	UserHandle string
	// Intent is the intent the session runs for. Nil when it has none.
	Intent *Intent
}

// Intent is an intent as the duplicate rule reads it.
type Intent struct {
	ID         uuid.UUID
	Status     domain.IntentStatus
	Class      domain.IntentClass
	Resolution domain.Resolution
	// SessionID is the live session that runs the intent, if any.
	SessionID *uuid.UUID
	// Matched is the intent this one was registered against. Nil when it
	// matched none.
	Matched *Intent
}

// Decision is a high-risk decision of the branch's session that is
// proposed or rejected, as the decision rule reads it.
type Decision struct {
	ID     uuid.UUID
	Status domain.DecisionStatus
	// Replaced says a decision of the same session supersedes this one and
	// is accepted, or was accepted and was later superseded in turn.
	Replaced bool
}

// Claim is one claim row on a changed file.
type Claim struct {
	Path       string
	SessionID  uuid.UUID
	UserHandle string
	// IntentID is the claiming session's intent, if any.
	IntentID   *uuid.UUID
	ReleasedAt *time.Time
	ExpiresAt  time.Time
}

// Facts are the rows a verdict reads.
type Facts struct {
	Branch Branch
	Files  []File
	// Sessions are the project's sessions whose ID ends in Branch.Suffix.
	// The service loads at most two, which is enough to tell one from
	// many. Only a lone match needs its Intent loaded.
	Sessions []Session
	// Claims are the claim rows on Files' keys that matter: every
	// unreleased one, and every one of the matched session's, released or
	// not.
	Claims []Claim
	// Decisions are the matched session's high-risk decisions that are
	// proposed or rejected. Only a lone match needs them loaded.
	Decisions []Decision
	Now       time.Time
}

// Rule names why a check failed.
type Rule string

// Rules (ADR-0008, section 4, and ADR-0009, section 4).
const (
	// RuleSession: a session branch names no session, or more than one.
	RuleSession Rule = "session"
	// RuleDuplicate: the session ran anyway against an intent that is
	// still active.
	RuleDuplicate Rule = "duplicate"
	// RuleUnclaimed: the session changed a file it never claimed.
	RuleUnclaimed Rule = "unclaimed"
	// RuleHeld: another session holds an active claim on a changed file.
	RuleHeld Rule = "held"
	// RuleDecision: the session has a high-risk decision that is proposed,
	// or rejected and not replaced by an accepted one of the same session.
	RuleDecision Rule = "decision"
)

// Finding is one reason the check failed.
type Finding struct {
	Rule Rule `json:"rule"`
	// Path is the changed file, as sent. Null for session, duplicate, and
	// decision.
	Path *string `json:"path"`
	// SessionID is the session the finding is about: the branch's own for
	// unclaimed and decision, the holder for held, and the one running the
	// matched intent for duplicate.
	SessionID *uuid.UUID `json:"session_id"`
	// IntentID is that session's intent, or the matched intent for
	// duplicate.
	IntentID *uuid.UUID `json:"intent_id"`
	// DecisionID is the decision that blocks the merge. Decision only.
	DecisionID *uuid.UUID `json:"decision_id,omitempty"`
}

// Conclusion is the outcome of a check.
type Conclusion string

// Conclusions, named as GitHub names check run conclusions.
const (
	Success Conclusion = "success"
	Failure Conclusion = "failure"
)

// Verdict is the answer to a merge check.
type Verdict struct {
	Conclusion Conclusion `json:"conclusion"`
	// Summary is Markdown, at most MaxSummaryBytes.
	Summary string `json:"summary"`
	// SessionID is the session the branch names, or null.
	SessionID *uuid.UUID `json:"session_id"`
	// Findings are the first MaxFindings findings. The check fails exactly
	// when there is at least one.
	Findings []Finding `json:"findings"`
	// FindingsOmitted counts the findings left out of Findings.
	FindingsOmitted int `json:"findings_omitted"`
}

// Decide applies the rules of ADR-0008, section 4, and ADR-0009, section 4.
// A session branch must name exactly one session. Its files must all have
// been claimed by that session, its intent must not have run anyway against
// one still active, and none of its high-risk decisions may wait for review
// or stand rejected. On any branch, no other session may hold an active
// claim on a changed file.
func Decide(f Facts) Verdict {
	var found []Finding
	var lines []string
	var own *Session
	head := branchLine(f)
	if f.Branch.Session && f.Branch.Suffix != "" && len(f.Sessions) == 1 {
		own = &f.Sessions[0]
	} else if f.Branch.Session {
		found = append(found, Finding{Rule: RuleSession})
		lines = append(lines, "- **session**: "+head)
	}

	if own != nil {
		if in := own.Intent; in != nil && ranAnyway(in) {
			m := in.Matched
			found = append(found, Finding{Rule: RuleDuplicate, SessionID: m.SessionID, IntentID: &m.ID})
			lines = append(lines, fmt.Sprintf("- **duplicate**: intent `%s` ran anyway against intent `%s`, which is still active.", in.ID, m.ID))
		}
		// The summary names a decision by ID only. Its title is agent text,
		// and a check run can be public.
		for _, d := range f.Decisions {
			var line string
			switch {
			case d.Status == domain.DecisionProposed:
				line = fmt.Sprintf("- **decision**: high-risk decision `%s` waits for a lead's review.", d.ID)
			case d.Status == domain.DecisionRejected && !d.Replaced:
				line = fmt.Sprintf("- **decision**: high-risk decision `%s` was rejected, and no accepted decision of this session supersedes it.", d.ID)
			default:
				continue
			}
			found = append(found, Finding{Rule: RuleDecision, SessionID: &own.ID, IntentID: ownIntent(own), DecisionID: &d.ID})
			lines = append(lines, line)
		}
	}

	claimed, holders := index(f, own)
	for _, file := range f.Files {
		if own != nil && (file.Key == "" || !claimed[file.Key]) {
			found = append(found, Finding{Rule: RuleUnclaimed, Path: &file.Path, SessionID: &own.ID, IntentID: ownIntent(own)})
			lines = append(lines, fmt.Sprintf("- **unclaimed** %s: the session never claimed it.", codeSpan(file.Path)))
		}
		if h, ok := holders[file.Key]; ok && file.Key != "" {
			found = append(found, Finding{Rule: RuleHeld, Path: &file.Path, SessionID: &h.SessionID, IntentID: h.IntentID})
			lines = append(lines, fmt.Sprintf("- **held** %s: session `%s` of %s holds it.", codeSpan(file.Path), h.SessionID, h.UserHandle))
		}
	}

	v := Verdict{Conclusion: Success, Findings: found}
	if own != nil {
		v.SessionID = &own.ID
	}
	if len(found) > 0 {
		v.Conclusion = Failure
	}
	if len(found) > MaxFindings {
		v.Findings, v.FindingsOmitted = found[:MaxFindings:MaxFindings], len(found)-MaxFindings
	}
	if v.Findings == nil {
		v.Findings = []Finding{}
	}
	v.Summary = summary(v.Conclusion, head, len(f.Files), lines)
	return v
}

// ranAnyway reports the duplicate rule: the intent was registered as an
// active duplicate with run_anyway, and the intent it matched is still
// active. A fork is a deliberate competing attempt and passes.
func ranAnyway(in *Intent) bool {
	return in.Class == domain.ClassActiveDuplicate && in.Resolution == domain.ResolutionRunAnyway &&
		in.Matched != nil && in.Matched.Status == domain.IntentActive
}

// index returns the keys the branch's session ever claimed, and the live
// claim another session holds on each key.
func index(f Facts, own *Session) (map[string]bool, map[string]Claim) {
	claimed := map[string]bool{}
	holders := map[string]Claim{}
	for _, c := range f.Claims {
		mine := own != nil && c.SessionID == own.ID
		switch {
		case mine:
			claimed[c.Path] = true
		case c.ReleasedAt == nil && c.ExpiresAt.After(f.Now):
			holders[c.Path] = c
		}
	}
	return claimed, holders
}

func ownIntent(s *Session) *uuid.UUID {
	if s.Intent == nil {
		return nil
	}
	return &s.Intent.ID
}

// branchLine says what the branch is, in one sentence.
func branchLine(f Facts) string {
	ref := codeSpan(f.Branch.Ref)
	switch {
	case !f.Branch.Session:
		return fmt.Sprintf("Branch %s is not a Zentri session branch, so only claims held by sessions were checked.", ref)
	case f.Branch.Suffix == "":
		return fmt.Sprintf("Branch %s is under zentri/ but does not have the shape zentri/<slug>-<id8>.", ref)
	case len(f.Sessions) == 0:
		return fmt.Sprintf("Branch %s names no session of this project: none has an ID ending in `%s`.", ref, f.Branch.Suffix)
	case len(f.Sessions) > 1:
		return fmt.Sprintf("Branch %s names more than one session of this project: their IDs all end in `%s`.", ref, f.Branch.Suffix)
	default:
		s := f.Sessions[0]
		return fmt.Sprintf("Branch %s is session `%s` of %s.", ref, s.ID, s.UserHandle)
	}
}

// summary renders the verdict as Markdown within MaxSummaryBytes. Lines
// that do not fit are counted instead.
func summary(c Conclusion, head string, files int, lines []string) string {
	var b strings.Builder
	if c == Success {
		b.WriteString("**Zentri merge check passed.**\n\n")
	} else {
		b.WriteString("**Zentri merge check failed.**\n\n")
	}
	b.WriteString(head)
	fmt.Fprintf(&b, "\n\nChecked %d %s.\n", files, plural(files, "file", "files"))
	if len(lines) > 0 {
		b.WriteString("\n")
	}
	// The tail is at most this long, so a line fits when it leaves room.
	const tailRoom = 64
	for i, l := range lines {
		if b.Len()+len(l)+1+tailRoom > MaxSummaryBytes {
			n := len(lines) - i
			fmt.Fprintf(&b, "\n%d more %s not listed.\n", n, plural(n, "finding is", "findings are"))
			break
		}
		b.WriteString(l)
		b.WriteString("\n")
	}
	return b.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// codeSpan renders untrusted text as a Markdown code span, which shows it
// literally: no emphasis, links, HTML, or mentions. The fence is one
// backtick longer than the longest run inside.
func codeSpan(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") || strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") {
		s = " " + s + " "
	}
	return fence + s + fence
}
