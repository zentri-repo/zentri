// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package stack

import "os/exec"

func ownGroup(*exec.Cmd) {}
