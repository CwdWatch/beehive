package core

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode"
)

func commandError(program string, e error) string {
	if e == exec.ErrNotFound || strings.Contains(e.Error(), "executable file not found") {
		return "spawn " + program + " ENOENT"
	}
	return fmt.Sprintf("spawn %s failed: %v", program, e)
}

// RunCommand runs a child with inherited standard streams and reports nonzero exits.
func RunCommand(program string, args []string, cwd string) error {
	cmd := exec.Command(program, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if cwd != "" {
		cmd.Dir = cwd
	}
	e := cmd.Run()
	if e == nil {
		return nil
	}
	if _, ok := e.(*exec.Error); ok {
		return fmt.Errorf("%s", commandError(program, e))
	}
	return fmt.Errorf("%s %s failed with %s", program, strings.Join(args, " "), exitStatus(e))
}
func exitStatus(e error) string {
	if x, ok := e.(*exec.ExitError); ok {
		if x.ExitCode() >= 0 {
			return fmt.Sprintf("code %d", x.ExitCode())
		}
		if status, ok := x.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return "signal " + status.Signal().String()
		}
		return "signal unknown"
	}
	return e.Error()
}

// RunCommandCapture captures output, trims successful stdout, and enforces timeout.
func RunCommandCapture(program string, args []string, cwd string, timeout time.Duration, env map[string]string) (string, error) {
	ctx := context.Background()
	cancel := func() {}
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = cwd
	cmd.Env = append(cmd.Environ())
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdin = nil
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	e := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("%s %s timed out after %dms", program, strings.Join(args, " "), timeout.Milliseconds())
	}
	if e == nil {
		return strings.TrimSpace(stdout.String()), nil
	}
	if _, ok := e.(*exec.Error); ok {
		return "", fmt.Errorf("%s", commandError(program, e))
	}
	detail := stderr.String()
	if strings.TrimSpace(detail) == "" {
		detail = stdout.String()
	}
	return "", fmt.Errorf("%s %s failed with %s: %s", program, strings.Join(args, " "), exitStatus(e), strings.TrimRightFunc(detail, unicode.IsSpace))
}
