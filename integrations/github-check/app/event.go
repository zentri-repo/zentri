// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// handledActions are the pull_request actions that run the check. Each one
// can change the head commit or make the pull request ready to merge.
var handledActions = map[string]bool{
	"opened":           true,
	"synchronize":      true,
	"reopened":         true,
	"ready_for_review": true,
}

// sessionBranchPrefix starts every Zentri session branch (ADR-0008, 3.1).
const sessionBranchPrefix = "zentri/"

const maxRefBytes = 1024

var (
	ownerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)
	namePattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	shaPattern   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

// Repo is a repository's owner and name, checked against GitHub's naming
// rules so both are safe in a URL path and a log line.
type Repo struct{ Owner, Name string }

// ParseRepo parses "owner/name".
func ParseRepo(fullName string) (Repo, error) {
	owner, name, ok := strings.Cut(fullName, "/")
	if !ok || !ownerPattern.MatchString(owner) || !namePattern.MatchString(name) || name == "." || name == ".." {
		return Repo{}, errors.New("not an owner/name repository")
	}
	return Repo{Owner: owner, Name: name}, nil
}

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// PullRequest is a pull_request event the merge check runs for, with every
// field it uses validated.
type PullRequest struct {
	Action         string
	InstallationID int64
	Repo           Repo
	Number         int
	HeadRef        string
	HeadSHA        string
	BaseRef        string
	// FromFork is true when the head branch lives in another repository, or
	// in a fork that was deleted.
	FromFork bool
}

type repoID struct {
	ID int64 `json:"id"`
}

type pullRequestPayload struct {
	Action      string `json:"action"`
	Number      int64  `json:"number"`
	PullRequest struct {
		Head struct {
			Ref  string  `json:"ref"`
			SHA  string  `json:"sha"`
			Repo *repoID `json:"repo"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	} `json:"pull_request"`
	Repository struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repository"`
	Installation *repoID `json:"installation"`
}

// parsePullRequest decodes a pull_request event. It reports handled false,
// with no error, for an action the check ignores, and validates the fields
// only for a handled action.
func parsePullRequest(body []byte) (pr PullRequest, handled bool, err error) {
	var p pullRequestPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return PullRequest{}, false, errors.New("payload is not a pull_request event")
	}
	if !handledActions[p.Action] {
		return PullRequest{Action: p.Action}, false, nil
	}
	repo, err := ParseRepo(p.Repository.FullName)
	if err != nil {
		return PullRequest{}, false, fmt.Errorf("repository.full_name: %w", err)
	}
	if p.Repository.ID <= 0 {
		return PullRequest{}, false, errors.New("repository.id is not a positive integer")
	}
	if p.Number <= 0 || p.Number > math.MaxInt32 {
		return PullRequest{}, false, errors.New("number is not a pull request number")
	}
	if p.Installation == nil || p.Installation.ID <= 0 {
		return PullRequest{}, false, errors.New("installation.id is not a positive integer")
	}
	head, base := p.PullRequest.Head, p.PullRequest.Base
	if !shaPattern.MatchString(head.SHA) {
		return PullRequest{}, false, errors.New("pull_request.head.sha is not a commit SHA")
	}
	if err := checkRef(head.Ref); err != nil {
		return PullRequest{}, false, fmt.Errorf("pull_request.head.ref: %w", err)
	}
	if err := checkRef(base.Ref); err != nil {
		return PullRequest{}, false, fmt.Errorf("pull_request.base.ref: %w", err)
	}
	return PullRequest{
		Action:         p.Action,
		InstallationID: p.Installation.ID,
		Repo:           repo,
		Number:         int(p.Number),
		HeadRef:        head.Ref,
		HeadSHA:        head.SHA,
		BaseRef:        base.Ref,
		FromFork:       head.Repo == nil || head.Repo.ID != p.Repository.ID,
	}, true, nil
}

// checkRef applies git's branch name rules (git check-ref-format), and also
// refuses every Unicode control character.
func checkRef(ref string) error {
	if ref == "" || len(ref) > maxRefBytes {
		return fmt.Errorf("is empty or over %d bytes", maxRefBytes)
	}
	if !utf8.ValidString(ref) {
		return errors.New("is not valid UTF-8")
	}
	if strings.ContainsFunc(ref, func(r rune) bool {
		return r == ' ' || unicode.IsControl(r) || strings.ContainsRune(`~^:?*[\`, r)
	}) {
		return errors.New("holds a space, a control character, or one of ~^:?*[\\")
	}
	if ref == "@" || strings.Contains(ref, "..") || strings.Contains(ref, "@{") || strings.Contains(ref, "//") ||
		strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".") {
		return errors.New("is not a valid branch name")
	}
	for _, seg := range strings.Split(ref, "/") {
		if strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return errors.New("is not a valid branch name")
		}
	}
	return nil
}

// Rerun is a check_run rerequested event: someone pressed Re-run on one of
// the App's check runs.
type Rerun struct {
	// Check is CheckName or AutomergeCheckName.
	Check string
	// AppID is the App that created the check run.
	AppID       int64
	PullRequest PullRequest
}

type checkRunPayload struct {
	Action   string `json:"action"`
	CheckRun struct {
		Name    string `json:"name"`
		HeadSHA string `json:"head_sha"`
		App     *struct {
			ID int64 `json:"id"`
		} `json:"app"`
		PullRequests []struct {
			Number int64 `json:"number"`
			Head   struct {
				Ref  string  `json:"ref"`
				SHA  string  `json:"sha"`
				Repo *repoID `json:"repo"`
			} `json:"head"`
			Base struct {
				Ref  string  `json:"ref"`
				Repo *repoID `json:"repo"`
			} `json:"base"`
		} `json:"pull_requests"`
	} `json:"check_run"`
	Repository struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repository"`
	Installation *repoID `json:"installation"`
}

// errNoPullRequest means the re-run check run names no pull request of this
// repository whose head is still the check run's commit. GitHub leaves the
// list empty for a pull request from a fork.
var errNoPullRequest = errors.New("check run has no open pull request at its commit")

// parseCheckRun decodes a check_run event. It reports handled false, with
// no error, for an action other than rerequested or a check the App does
// not own by name. It takes the first pull request whose head is the check
// run's commit and whose base is this repository.
func parseCheckRun(body []byte) (rr Rerun, handled bool, err error) {
	var p checkRunPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return Rerun{}, false, errors.New("payload is not a check_run event")
	}
	name := p.CheckRun.Name
	if p.Action != "rerequested" || (name != CheckName && name != AutomergeCheckName) {
		return Rerun{PullRequest: PullRequest{Action: p.Action}}, false, nil
	}
	repo, err := ParseRepo(p.Repository.FullName)
	if err != nil {
		return Rerun{}, false, fmt.Errorf("repository.full_name: %w", err)
	}
	if p.Repository.ID <= 0 {
		return Rerun{}, false, errors.New("repository.id is not a positive integer")
	}
	if p.Installation == nil || p.Installation.ID <= 0 {
		return Rerun{}, false, errors.New("installation.id is not a positive integer")
	}
	if p.CheckRun.App == nil || p.CheckRun.App.ID <= 0 {
		return Rerun{}, false, errors.New("check_run.app.id is not a positive integer")
	}
	if !shaPattern.MatchString(p.CheckRun.HeadSHA) {
		return Rerun{}, false, errors.New("check_run.head_sha is not a commit SHA")
	}
	rr = Rerun{Check: name, AppID: p.CheckRun.App.ID}
	for _, c := range p.CheckRun.PullRequests {
		if c.Head.SHA != p.CheckRun.HeadSHA || c.Base.Repo == nil || c.Base.Repo.ID != p.Repository.ID {
			continue
		}
		if c.Number <= 0 || c.Number > math.MaxInt32 {
			return Rerun{}, false, errors.New("check_run.pull_requests.number is not a pull request number")
		}
		if err := checkRef(c.Head.Ref); err != nil {
			return Rerun{}, false, fmt.Errorf("check_run.pull_requests.head.ref: %w", err)
		}
		if err := checkRef(c.Base.Ref); err != nil {
			return Rerun{}, false, fmt.Errorf("check_run.pull_requests.base.ref: %w", err)
		}
		rr.PullRequest = PullRequest{
			Action:         p.Action,
			InstallationID: p.Installation.ID,
			Repo:           repo,
			Number:         int(c.Number),
			HeadRef:        c.Head.Ref,
			HeadSHA:        c.Head.SHA,
			BaseRef:        c.Base.Ref,
			FromFork:       c.Head.Repo == nil || c.Head.Repo.ID != p.Repository.ID,
		}
		return rr, true, nil
	}
	return rr, true, errNoPullRequest
}
