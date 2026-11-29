// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package sandbox

import "io/fs"

// owner has no uid to report off Unix, so no marker is trusted there.
func owner(fs.FileInfo) (int, bool) { return 0, false }
