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

	mu   sync.Mutex
	runs []MockCheckRun
}

// MockCheckRun is a check run MockGitHub recorded.
type MockCheckRun struct {
	InstallationID int64
	Repo           Repo
	Run            CheckRun
}

// PullRequestFiles implements GitHub.
func (m *MockGitHub) PullRequestFiles(context.Context, int64, Repo, int) ([]string, error) {
	if m.FilesErr != nil {
		return nil, m.FilesErr
	}
	return slices.Clone(m.Files), nil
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

// MockCoordinator is an in-memory Coordinator. It returns Result, or Err,
// and records every call.
type MockCoordinator struct {
	Result MergeCheckResult
	Err    error

	mu    sync.Mutex
	calls []MockMergeCheck
}

// MockMergeCheck is a call MockCoordinator recorded.
type MockMergeCheck struct {
	ProjectID string
	Request   MergeCheckRequest
}

// MergeCheck implements Coordinator.
func (m *MockCoordinator) MergeCheck(_ context.Context, projectID string, req MergeCheckRequest) (MergeCheckResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, MockMergeCheck{ProjectID: projectID, Request: req})
	if m.Err != nil {
		return MergeCheckResult{}, m.Err
	}
	return m.Result, nil
}

// Calls returns the recorded calls in order.
func (m *MockCoordinator) Calls() []MockMergeCheck {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}
