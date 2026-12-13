// SPDX-License-Identifier: Apache-2.0

//go:build unix

package stack

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ownGroup keeps a terminal's Ctrl-C away from cmd. Without it, a Ctrl-C
// during a cleanup stops docker halfway and leaves containers behind. When
// cmd's context ends, docker and its Compose plugin are interrupted together.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
