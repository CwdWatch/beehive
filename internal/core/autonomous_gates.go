package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
