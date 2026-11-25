// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
)

// dirCache keeps model responses as files named by request hash, so a
// calibration rerun skips the model calls it already made. A cache hit
// takes no model time, so a run that measures latency goes without one.
type dirCache struct{ dir string }

func (c dirCache) path(key string) string { return filepath.Join(c.dir, key[:2], key) }

func (c dirCache) Get(key string) ([]byte, bool) {
	b, err := os.ReadFile(c.path(key))
	return b, err == nil
}

// Put writes through a temporary file, so an interrupted run leaves no
// partial entry. A failed write only costs a model call on the next run.
func (c dirCache) Put(key string, body []byte) {
	p := c.path(key)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(body)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), p) != nil {
		_ = os.Remove(tmp.Name())
	}
}
