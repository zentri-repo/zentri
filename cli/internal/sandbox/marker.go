// SPDX-License-Identifier: Apache-2.0

// Package sandbox holds what zentri needs inside an OpenShell sandbox
// (ADR-0008 section 3).
//
// The sandbox marker is a root-owned file at /etc/zentri/sandbox that
// `zentri kit render --target sandbox` writes into an image. It switches
// the hooks into sandbox mode, where edits_fail_open comes only from
// ZENTRI_EDITS_FAIL_OPEN. The agent cannot forge it: it runs as uid 1000,
// the policy makes /etc read-only under Landlock, and an upload cannot
// reach a read-only path. Outside a sandbox, creating it takes root. An
// environment variable would not do, because an agent sets those for every
// process it starts.
package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// MarkerPath is where the images put the marker.
const MarkerPath = "/etc/zentri/sandbox"

// MarkerText is the whole content of the marker file.
const MarkerText = "This image runs Zentri sessions in an OpenShell sandbox. zentri reads this file; do not edit it.\n"

// Marker finds the sandbox marker.
type Marker struct {
	// Path is the marker file. Empty means there is no marker to find.
	Path string
	// Owner is the uid that must own the file and its directory: 0, except
	// in tests.
	Owner int
}

// System is the marker the images write.
func System() Marker { return Marker{Path: MarkerPath} }

// Detect reports whether this process runs in a Zentri sandbox. It returns
// false when there is no marker. It returns an error when a file is at the
// path but is not a marker the owner wrote: a symlink, another owner, a
// mode that lets someone else write it or its directory, or other content.
// A caller treats that error as sandbox mode and fails closed.
func (m Marker) Detect() (bool, error) {
	if m.Path == "" {
		return false, nil
	}
	fi, err := os.Lstat(m.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sandbox marker: %w", err)
	}
	if err := m.trusted(fi); err != nil {
		return false, fmt.Errorf("sandbox marker %s: %w", m.Path, err)
	}
	dir, err := os.Stat(filepath.Dir(m.Path))
	if err != nil {
		return false, fmt.Errorf("sandbox marker: %w", err)
	}
	if err := m.trusted(dir); err != nil {
		return false, fmt.Errorf("sandbox marker directory %s: %w", filepath.Dir(m.Path), err)
	}
	f, err := os.Open(m.Path)
	if err != nil {
		return false, fmt.Errorf("sandbox marker: %w", err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, int64(len(MarkerText))+1))
	if err != nil {
		return false, fmt.Errorf("sandbox marker: %w", err)
	}
	if !bytes.Equal(b, []byte(MarkerText)) {
		return false, fmt.Errorf("sandbox marker %s: unexpected content", m.Path)
	}
	return true, nil
}

// trusted accepts a regular file or a directory that only the owner can
// write.
func (m Marker) trusted(fi fs.FileInfo) error {
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return errors.New("is a symlink")
	case !fi.Mode().IsRegular() && !fi.IsDir():
		return errors.New("is not a regular file")
	case fi.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("mode %v lets others write it", fi.Mode().Perm())
	}
	uid, ok := owner(fi)
	if !ok {
		return errors.New("has no owner on this platform")
	}
	if uid != m.Owner {
		return fmt.Errorf("is owned by uid %d, not %d", uid, m.Owner)
	}
	return nil
}
