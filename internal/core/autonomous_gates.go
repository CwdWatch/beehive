package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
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

const maxChildProcessOutputBytes = 1024 * 1024
const snapshotTimeout = 10 * time.Second

type cappedOutput struct {
	bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedOutput) Write(p []byte) (int, error) {
	n := len(p)
	room := b.limit - b.Len()
	if room > 0 {
		if room > n {
			room = n
		}
		_, _ = b.Buffer.Write(p[:room])
	}
	if room < n {
		b.truncated = true
	}
	return n, nil
}

func (r ShellGateRunner) RunGate(ctx context.Context, command string, timeoutMS uint64) ChildProcessResult {
	result, err := RunGateCommand(ctx, command, r.Cwd, timeoutMS)
	if err != nil {
		return ChildProcessResult{Error: err.Error()}
	}
	return result
}

// RunGateCommand executes a configured gate, draining both capped output streams until exit.
func RunGateCommand(ctx context.Context, command, cwd string, timeoutMS uint64) (ChildProcessResult, error) {
	shell, err := GetShellConfig(nil)
	if err != nil {
		return ChildProcessResult{}, err
	}
	const maxDurationMS = uint64(math.MaxInt64 / int64(time.Millisecond))
	timeout := time.Duration(min(max(timeoutMS, 1), maxDurationMS)) * time.Millisecond
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := append(append([]string(nil), shell.Args...), command)
	cmd := exec.CommandContext(ctx, shell.Shell, args...)
	cmd.Dir = cwd
	SetNewProcessGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		if KillProcessGroupOrPID(cmd.Process.Pid, cmd.Process.Pid, SignalKill) {
			return nil
		}
		return os.ErrProcessDone
	}
	stdout, stderr := &cappedOutput{limit: maxChildProcessOutputBytes}, &cappedOutput{limit: maxChildProcessOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	result := ChildProcessResult{Stdout: stdout.String(), Stderr: stderr.String(), OutputTruncated: stdout.truncated || stderr.truncated}
	if err == nil {
		code := int32(0)
		result.Status = &code
		return result, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.TimedOut = true
		return result, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if code := exitErr.ExitCode(); code >= 0 {
			n := int32(code)
			result.Status = &n
		}
		return result, nil
	}
	return ChildProcessResult{}, err
}

var snapshotExcludes = []string{"verification", "target", ".vf-beehive", "Cargo.lock", "submission.tar.gz", "runner_args.log"}
var snapshotGitOverrides = []string{"-c", "core.fsmonitor=false", "-c", "diff.autoRefreshIndex=false", "--no-optional-locks"}
var snapshotStatusArgs = []string{"status", "--porcelain=v1", "-z", "-uall", "--no-renames", "--ignore-submodules=none"}
var snapshotDiffArgs = []string{"diff", "--no-ext-diff", "--no-textconv", "--submodule=short", "--binary", "HEAD", "--ignore-submodules=none"}

func (r ShellGateRunner) CaptureSnapshot(ctx context.Context) *GitWorktreeSnapshot {
	return CaptureGitWorktreeSnapshot(ctx, r.Cwd)
}
func CaptureGitWorktreeSnapshot(ctx context.Context, cwd string) *GitWorktreeSnapshot {
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	pathspec := []string{"--", "."}
	for _, exclude := range snapshotExcludes {
		pathspec = append(pathspec, ":(exclude)"+exclude)
	}
	status := runGitSnapshot(ctx, cwd, snapshotStatusArgs, pathspec)
	if status == nil {
		return nil
	}
	diff := runGitSnapshot(ctx, cwd, snapshotDiffArgs, pathspec)
	if diff == nil {
		return nil
	}
	return &GitWorktreeSnapshot{Status: *status, Diff: *diff, UntrackedHash: hashUntrackedFiles(cwd, *status)}
}
func runGitSnapshot(ctx context.Context, cwd string, command, pathspec []string) *string {
	args := append([]string(nil), snapshotGitOverrides...)
	args = append(args, command...)
	args = append(args, pathspec...)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = cwd
	cmd.Env = append(cmd.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1")
	out, errout := &cappedOutput{limit: maxChildProcessOutputBytes}, &cappedOutput{limit: maxChildProcessOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = errout
	if err := cmd.Run(); err != nil || out.truncated || errout.truncated {
		return nil
	}
	s := out.String()
	return &s
}
func untrackedPathsFromStatus(status string) []string {
	var paths []string
	for _, entry := range strings.Split(status, "\x00") {
		if strings.HasPrefix(entry, "?? ") {
			paths = append(paths, entry[3:])
		}
	}
	sort.Strings(paths)
	return paths
}
func hashUntrackedFiles(cwd, status string) string {
	h := sha256.New()
	for _, name := range untrackedPathsFromStatus(status) {
		_, _ = io.WriteString(h, name)
		_, _ = h.Write([]byte{0})
		_, _ = io.WriteString(h, hashUntrackedPath(filepath.Join(cwd, name)))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
func hashUntrackedPath(path string) string {
	info, err := os.Lstat(path)
	if err != nil {
		return "missing"
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, e := os.Readlink(path)
		if e != nil {
			return "symlink:" + e.Error()
		}
		return "symlink:" + target
	}
	if !info.Mode().IsRegular() {
		return fmt.Sprintf("other:%d:%d", info.Size(), info.ModTime().UnixMilli())
	}
	contents, e := os.ReadFile(path)
	if e != nil {
		return "error:" + e.Error()
	}
	digest := sha256.Sum256(contents)
	return "file:" + hex.EncodeToString(digest[:])
}

func ShouldAutonomouslyContinue(ctx context.Context, state *AutonomousRuntimeState, stopReason string, runner ShellGateRunner) AutonomousDecision {
	if !state.Enabled || stopReason == "error" || stopReason == "aborted" {
		return AutonomousDecision{false, AutonomousNotNeeded}
	}
	gateResult := refreshAutonomousQualityGates(ctx, state, runner)
	if gateResult != nil && *gateResult == AutonomousGatePassed {
		return AutonomousDecision{false, AutonomousNotNeeded}
	}
	limit := autonomousLimitReached(state, nowMillis()) != ""
	if gateResult != nil && *gateResult == AutonomousGateRetryExhausted {
		return AutonomousDecision{false, AutonomousDecisionLimitReached}
	}
	if limit {
		return AutonomousDecision{false, AutonomousDecisionLimitReached}
	}
	if gateResult != nil && *gateResult == AutonomousGateFailed {
		return AutonomousDecision{true, AutonomousDecisionGateFailed}
	}
	return AutonomousDecision{true, AutonomousMissingTerminalEvidence}
}
func refreshAutonomousQualityGates(ctx context.Context, state *AutonomousRuntimeState, runner ShellGateRunner) *AutonomousGateResult {
	if !state.Enabled || len(state.Gates.Commands) == 0 {
		return nil
	}
	for _, command := range state.Gates.Commands {
		current := runner.CaptureSnapshot(ctx)
		same := state.LastGateFailure != nil && state.LastGateFailure.Command == command && state.LastGateFailureSnapshot != nil && snapshotsEqual(current, state.LastGateFailureSnapshot)
		if same {
			attempt := state.GateAttempts[command] + 1
			state.GateAttempts[command] = attempt
			failure := *state.LastGateFailure
			failure.Attempt = attempt
			failure.ExitText = "not rerun: workspace unchanged since previous failed gate"
			failure.Output = "The autonomous gate was not rerun because the workspace has not changed since this failure. Edit source files, tests, or a blocker artifact before attempting to finish again."
			state.LastGateFailure = &failure
			return gateAttemptResult(attempt, state.Gates.MaxRetries)
		}
		result := runner.RunGate(ctx, command, state.Gates.TimeoutMS)
		if result.Status != nil && *result.Status == 0 && result.Error == "" && !result.TimedOut {
			state.GateAttempts[command] = 0
			if state.LastGateFailure != nil && state.LastGateFailure.Command == command {
				state.LastGateFailure = nil
				state.LastGateFailureSnapshot = nil
			}
			continue
		}
		attempt := state.GateAttempts[command] + 1
		state.GateAttempts[command] = attempt
		output := strings.TrimSpace(strings.TrimSpace(result.Stdout) + "\n" + strings.TrimSpace(result.Stderr))
		state.LastGateFailure = &AgentAutonomousGateFailure{Command: command, Attempt: attempt, ExitText: formatGateExit(result), Output: truncateGateOutput(output, result.OutputTruncated)}
		state.LastGateFailureSnapshot = runner.CaptureSnapshot(ctx)
		return gateAttemptResult(attempt, state.Gates.MaxRetries)
	}
	state.LastGateFailure = nil
	state.LastGateFailureSnapshot = nil
	passed := AutonomousGatePassed
	return &passed
}
func snapshotsEqual(a, b *GitWorktreeSnapshot) bool {
	return a != nil && b != nil && a.Status == b.Status && a.Diff == b.Diff && a.UntrackedHash == b.UntrackedHash
}
func gateAttemptResult(attempt, maxRetries uint64) *AutonomousGateResult {
	r := AutonomousGateFailed
	if attempt > maxRetries {
		r = AutonomousGateRetryExhausted
	}
	return &r
}
func formatGateExit(r ChildProcessResult) string {
	if r.TimedOut {
		return "timed out"
	}
	if r.Error != "" {
		return r.Error
	}
	if r.Status != nil {
		return fmt.Sprintf("exited with code %d", *r.Status)
	}
	return "killed by signal"
}
func truncateGateOutput(s string, truncated bool) string {
	if len([]rune(s)) <= maxGateOutputChars && !truncated {
		return s
	}
	rs := []rune(s)
	if len(rs) > maxGateOutputChars {
		rs = rs[:maxGateOutputChars]
	}
	return string(rs) + "\n... [truncated]"
}
