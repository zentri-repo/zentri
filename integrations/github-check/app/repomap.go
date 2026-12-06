// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

const maxRepoMapBytes = 1 << 20

// RepoMap maps repositories to Zentri project IDs. Lookups ignore case, as
// GitHub does for repository names.
type RepoMap struct {
	projects map[string]string
	// repos lists each project's repositories, as the file spells them.
	repos map[string][]Repo
}

// repoMapFile is the repo map's file format:
//
//	{"repositories": {"acme/api": "0b5c4f3e-8d0a-4b8e-9a43-2f1f1f6f6c11"}}
type repoMapFile struct {
	Repositories map[string]string `json:"repositories"`
}

// LoadRepoMap reads a repo map file. It refuses a file others can write.
func LoadRepoMap(path string) (RepoMap, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return RepoMap{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return RepoMap{}, err
	}
	// Whoever can write the map can point a repository at another project.
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o002 != 0 {
		return RepoMap{}, fmt.Errorf("%s must be a regular file that others cannot write", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxRepoMapBytes+1))
	if err != nil {
		return RepoMap{}, err
	}
	if len(b) > maxRepoMapBytes {
		return RepoMap{}, fmt.Errorf("%s is over %d bytes", path, maxRepoMapBytes)
	}
	m, err := ParseRepoMap(b)
	if err != nil {
		return RepoMap{}, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// ParseRepoMap parses a repo map. Each key must be an owner/name repository,
// each value a project UUID, and the map must name at least one repository.
func ParseRepoMap(b []byte) (RepoMap, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var f repoMapFile
	if err := dec.Decode(&f); err != nil {
		return RepoMap{}, fmt.Errorf("repo map is not valid: %w", err)
	}
	if dec.More() {
		return RepoMap{}, errors.New("repo map holds more than one JSON value")
	}
	if len(f.Repositories) == 0 {
		return RepoMap{}, errors.New("repo map names no repositories")
	}
	m := RepoMap{projects: make(map[string]string, len(f.Repositories)), repos: map[string][]Repo{}}
	for name, project := range f.Repositories {
		repo, err := ParseRepo(name)
		if err != nil {
			return RepoMap{}, fmt.Errorf("repo map key %q: %w", name, err)
		}
		id, err := uuid.Parse(project)
		if err != nil || len(project) != 36 {
			return RepoMap{}, fmt.Errorf("repo map value for %s is not a project UUID", repo)
		}
		key := strings.ToLower(repo.String())
		if _, dup := m.projects[key]; dup {
			return RepoMap{}, fmt.Errorf("repo map names %s twice, ignoring case", repo)
		}
		m.projects[key] = id.String()
		m.repos[id.String()] = append(m.repos[id.String()], repo)
	}
	return m, nil
}

// Project returns the project ID mapped to repo.
func (m RepoMap) Project(repo Repo) (string, bool) {
	id, ok := m.projects[strings.ToLower(repo.String())]
	return id, ok
}

// Repo returns the one repository mapped to projectID. A project that no
// repository or several map to has none: the App cannot tell where its
// pull request goes.
func (m RepoMap) Repo(projectID string) (Repo, bool) {
	id, err := uuid.Parse(projectID)
	if err != nil {
		return Repo{}, false
	}
	repos := m.repos[id.String()]
	if len(repos) != 1 {
		return Repo{}, false
	}
	return repos[0], true
}

// Len returns the number of mapped repositories.
func (m RepoMap) Len() int { return len(m.projects) }
