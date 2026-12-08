// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"slices"
	"sync"
)

// MockGitHub is an in-memory GitHub. It returns Files, or FilesErr, and
// records every check run.
type MockGitHub struct {
	Files    []string
	FilesErr error

	mu       sync.Mutex
	runs     []MockCheckRun
	listings int
}

// MockCheckRun is a check run MockGitHub recorded.
type MockCheckRun struct {
	InstallationID int64
	Repo           Repo
	Run            CheckRun
}

// PullRequestFiles implements GitHub.
func (m *MockGitHub) PullRequestFiles(context.Context, int64, Repo, int) ([]string, error) {
	m.mu.Lock()
	m.listings++
	m.mu.Unlock()
	if m.FilesErr != nil {
		return nil, m.FilesErr
	}
	return slices.Clone(m.Files), nil
}

// FileListings counts PullRequestFiles calls.
func (m *MockGitHub) FileListings() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listings
}

// CreateCheckRun implements GitHub.
func (m *MockGitHub) CreateCheckRun(_ context.Context, installationID int64, repo Repo, run CheckRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs = append(m.runs, MockCheckRun{InstallationID: installationID, Repo: repo, Run: run})
	return nil
}

// CheckRuns returns the recorded check runs in order.
func (m *MockGitHub) CheckRuns() []MockCheckRun {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.runs)
}

// MockCoordinator is an in-memory Coordinator. The merge check returns
// Result, or Err; the eligibility check returns Automerge, or AutomergeErr.
// It records every call.
type MockCoordinator struct {
	Result       MergeCheckResult
	Err          error
	Automerge    AutomergeResult
	AutomergeErr error

	mu    sync.Mutex
	calls []MockMergeCheck
}

// MockMergeCheck is a call MockCoordinator recorded. Check is CheckName or
// AutomergeCheckName.
type MockMergeCheck struct {
	Check     string
	ProjectID string
	Request   MergeCheckRequest
}

// MergeCheck implements Coordinator.
func (m *MockCoordinator) MergeCheck(_ context.Context, projectID string, req MergeCheckRequest) (MergeCheckResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, MockMergeCheck{Check: CheckName, ProjectID: projectID, Request: req})
	if m.Err != nil {
		return MergeCheckResult{}, m.Err
	}
	return m.Result, nil
}

// AutomergeCheck implements Coordinator.
func (m *MockCoordinator) AutomergeCheck(_ context.Context, projectID string, req MergeCheckRequest) (AutomergeResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, MockMergeCheck{Check: AutomergeCheckName, ProjectID: projectID, Request: req})
	if m.AutomergeErr != nil {
		return AutomergeResult{}, m.AutomergeErr
	}
	return m.Automerge, nil
}

// Calls returns the recorded calls in order.
func (m *MockCoordinator) Calls() []MockMergeCheck {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

// MockEvents is an in-memory PREvents. It returns Err and records every
// event.
type MockEvents struct {
	Err error

	mu     sync.Mutex
	events []RunPREvent
}

// RecordPullRequestEvent implements PREvents.
func (m *MockEvents) RecordPullRequestEvent(_ context.Context, ev RunPREvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, ev)
	return m.Err
}

// Events returns the recorded events in order.
func (m *MockEvents) Events() []RunPREvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.events)
}
