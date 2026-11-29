// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sandbox

import (
	"io/fs"
	"syscall"
)

// owner is the uid that owns fi.
func owner(fi fs.FileInfo) (int, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
