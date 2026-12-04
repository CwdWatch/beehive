//go:build !windows

package core

import "os/exec"

func hideKernelProcess(cmd *exec.Cmd) {}
