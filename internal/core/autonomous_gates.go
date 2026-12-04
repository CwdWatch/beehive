package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os/exec"
	"strings"
	"time"
)

const maxGateOutputChars = 6000

type ChildProcessResult struct {
	Status          *int32 `json:"status,omitempty"`
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	Error           string `json:"error,omitempty"`
	TimedOut        bool   `json:"timedOut"`
	OutputTruncated bool   `json:"outputTruncated"`
}
type ShellGateRunner struct{ Cwd string }

func NewShellGateRunner(cwd string) ShellGateRunner { return ShellGateRunner{Cwd: cwd} }
func (r ShellGateRunner) RunGate(ctx context.Context, command string, timeoutMS uint64) ChildProcessResult {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/bash", "-c", command)
	cmd.Dir = r.Cwd
	var out, errout bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errout
	err := cmd.Run()
	result := ChildProcessResult{Stdout: out.String(), Stderr: errout.String()}
	if err == nil {
		code := int32(0)
		result.Status = &code
		return result
	}
	if ctx.Err() == context.DeadlineExceeded {
		result.TimedOut = true
		result.Error = "gate command timed out"
		return result
	}
	if e, ok := err.(*exec.ExitError); ok {
		code := int32(e.ExitCode())
		result.Status = &code
	} else {
		result.Error = err.Error()
	}
	if len(result.Stdout) > maxGateOutputChars {
		result.Stdout = result.Stdout[:maxGateOutputChars]
		result.OutputTruncated = true
	}
	if len(result.Stderr) > maxGateOutputChars {
		result.Stderr = result.Stderr[:maxGateOutputChars]
		result.OutputTruncated = true
	}
	return result
}
func (r ShellGateRunner) CaptureSnapshot(ctx context.Context) *GitWorktreeSnapshot {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	status := runGit(ctx, r.Cwd, "status", "--porcelain=v1", "--untracked-files=all")
	diff := runGit(ctx, r.Cwd, "diff", "--no-ext-diff", "--binary", "HEAD")
	u := runGit(ctx, r.Cwd, "ls-files", "--others", "--exclude-standard")
	if status == nil || diff == nil || u == nil {
		return nil
	}
	sum := sha256.Sum256([]byte(*u))
	return &GitWorktreeSnapshot{Status: *status, Diff: *diff, UntrackedHash: hex.EncodeToString(sum[:])}
}
func runGit(ctx context.Context, cwd string, args ...string) *string {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = cwd
	cmd.Env = append(cmd.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	b, e := cmd.Output()
	if e != nil {
		return nil
	}
	s := strings.TrimSpace(string(b))
	return &s
}
