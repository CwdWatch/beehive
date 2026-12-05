package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

type bashOutcome struct {
	Output         string  `json:"output"`
	ExitCode       *int    `json:"exitCode,omitempty"`
	Cancelled      bool    `json:"cancelled"`
	Truncated      bool    `json:"truncated"`
	FullOutputPath *string `json:"fullOutputPath,omitempty"`
}

var bashANSI = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|[@-_])`)

func sanitizeBashOutput(s string) string {
	s = bashANSI.ReplaceAllString(s, "")
	var b strings.Builder
	for _, r := range s {
		if r == '\t' || r == '\n' {
			b.WriteRune(r)
			continue
		}
		if r == '\r' || r < 0x20 || r >= 0xfff9 && r <= 0xfffb {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
func truncateBashTail(s string) (string, bool) {
	lines := strings.Split(s, "\n")
	if len(lines) <= DefaultBashMaxLines && len(s) <= DefaultBashMaxBytes {
		return s, false
	}
	out := make([]string, 0, DefaultBashMaxLines)
	n := 0
	for i := len(lines) - 1; i >= 0 && len(out) < DefaultBashMaxLines; i-- {
		line := lines[i]
		add := len(line)
		if len(out) > 0 {
			add++
		}
		if n+add > DefaultBashMaxBytes {
			if len(out) == 0 {
				line = tailBashBytes(line, DefaultBashMaxBytes)
				out = append(out, line)
			}
			break
		}
		n += add
		out = append(out, line)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return strings.Join(out, "\n"), true
}
func tailBashBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !isUTF8Boundary(s, i) {
		i++
	}
	return s[i:]
}
func isUTF8Boundary(s string, i int) bool { return i >= len(s) || s[i]&0xc0 != 0x80 }

func (w *Worker) HandleExecuteBash(payload json.RawMessage) DaemonResponse {
	const c = "execute_bash"
	if err := w.requireCreated(c); err != nil {
		return responseFailure(nil, c, err.Error(), nil)
	}
	var p struct {
		Command   string  `json:"command"`
		Exclude   bool    `json:"excludeFromContext"`
		Transient bool    `json:"transient"`
		RunID     *string `json:"runId"`
	}
	if json.Unmarshal(payload, &p) != nil || p.Command == "" {
		return responseFailure(nil, c, "execute_bash requires a command", nil)
	}
	if w.userBash == nil {
		w.userBash = NewUserBash()
	}
	ctx, ok := w.userBash.Claim()
	if !ok {
		return responseFailure(nil, c, "A bash command is already running", nil)
	}
	identity := map[string]any{}
	if p.Transient {
		identity["transient"] = true
	}
	if p.RunID != nil {
		identity["runId"] = *p.RunID
	}
	start := map[string]any{"type": "bash_start", "command": p.Command, "excludeFromContext": p.Exclude}
	for k, v := range identity {
		start[k] = v
	}
	w.emitEngineWorkerEvent(start)
	go func() {
		result, err := w.runUserBash(ctx, p.Command, true)
		if !p.Transient {
			w.recordBashResult(p.Command, result, p.Exclude)
		}
		w.userBash.Release()
		end := map[string]any{"type": "bash_end", "exitCode": result.ExitCode, "cancelled": result.Cancelled, "truncated": result.Truncated}
		if result.FullOutputPath != nil {
			end["fullOutputPath"] = *result.FullOutputPath
		}
		if err != nil {
			end["errorMessage"] = err.Error()
		}
		for k, v := range identity {
			end[k] = v
		}
		w.emitEngineWorkerEvent(end)
		select {
		case w.Work <- struct{}{}:
		default:
		}
	}()
	return responseSuccess(nil, c, nil)
}
func (w *Worker) HandleExecuteBashAndWait(payload json.RawMessage) DaemonResponse {
	const c = "execute_bash_and_wait"
	if err := w.requireCreated(c); err != nil {
		return responseFailure(nil, c, err.Error(), nil)
	}
	var p struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(payload, &p) != nil || p.Command == "" {
		return responseFailure(nil, c, "execute_bash_and_wait requires a command", nil)
	}
	if w.userBash == nil {
		w.userBash = NewUserBash()
	}
	run := w.userBash.BeginAwaited()
	defer run.Close()
	result, err := w.runUserBash(run.Context, p.Command, false)
	if err != nil {
		return responseFailure(nil, c, err.Error(), nil)
	}
	w.recordBashResult(p.Command, result, false)
	return responseSuccess(nil, c, result)
}
func (w *Worker) runUserBash(ctx context.Context, command string, stream bool) (bashOutcome, error) {
	cwd := w.Snapshot().CWD
	if cwd == "" {
		return bashOutcome{}, fmt.Errorf("Working directory does not exist: %s\nCannot execute bash commands.", cwd)
	}
	settings := core.CreateSettingsManager(cwd, w.Config.AgentDir).Settings()
	resolved := command
	if settings.ShellCommandPrefix != nil && *settings.ShellCommandPrefix != "" {
		resolved = *settings.ShellCommandPrefix + "\n" + command
	}
	shell, e := core.GetShellConfig(settings.ShellPath)
	if e != nil {
		return bashOutcome{}, e
	}
	cmd := exec.Command(shell.Shell, append(shell.Args, resolved)...)
	cmd.Dir = cwd
	core.SetNewProcessGroup(cmd)
	out, e := cmd.StdoutPipe()
	if e != nil {
		return bashOutcome{}, e
	}
	er, e := cmd.StderrPipe()
	if e != nil {
		return bashOutcome{}, e
	}
	if e = cmd.Start(); e != nil {
		return bashOutcome{}, e
	}
	chunks := make(chan string, 16)
	done := make(chan struct{}, 2)
	read := func(r io.Reader) {
		b := make([]byte, 8192)
		for {
			n, err := r.Read(b)
			if n > 0 {
				chunks <- sanitizeBashOutput(string(b[:n]))
			}
			if err != nil {
				break
			}
		}
		done <- struct{}{}
	}
	go read(out)
	go read(er)
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	var tail strings.Builder
	total := 0
	var spill *os.File
	var spillPath string
	finished := 0
	exited := false
	var waitErr error
	var grace <-chan time.Time
	forceClose := func() { _ = out.Close(); _ = er.Close() }
	for finished < 2 || !exited {
		select {
		case s := <-chunks:
			if s == "" {
				continue
			}
			total += len(s)
			if spill == nil && total > DefaultBashMaxBytes {
				f, err := os.CreateTemp("", "pa-bash-*.log")
				if err == nil {
					spill, spillPath = f, f.Name()
					_, _ = f.WriteString(tail.String())
				}
			}
			if spill != nil {
				_, _ = spill.WriteString(s)
			}
			tail.WriteString(s)
			if tail.Len() > StreamBashMaxBytes {
				kept := tailBashBytes(tail.String(), StreamBashMaxBytes)
				tail.Reset()
				tail.WriteString(kept)
			}
			if stream {
				w.emitEngineWorkerEvent(map[string]any{"type": "bash_output", "chunk": s})
			}
		case <-done:
			finished++
		case waitErr = <-wait:
			exited = true
			graceTimer := time.NewTimer(100 * time.Millisecond)
			defer graceTimer.Stop()
			grace = graceTimer.C
		case <-ctx.Done():
			if cmd.Process != nil {
				_ = core.KillProcessGroupOrPID(cmd.Process.Pid, cmd.Process.Pid, core.SignalKill)
				_ = cmd.Process.Kill()
			}
		case <-grace:
			forceClose()
			finished = 2
			grace = nil
		}
	}
	if spill != nil {
		_ = spill.Close()
	}
	text, trunc := truncateBashTail(tail.String())
	result := bashOutcome{Output: text, Cancelled: ctx.Err() != nil, Truncated: trunc}
	if !result.Cancelled {
		code := 0
		if waitErr != nil {
			if x, ok := waitErr.(*exec.ExitError); ok {
				code = x.ExitCode()
			} else {
				return result, waitErr
			}
		}
		result.ExitCode = &code
	}
	if trunc && spill == nil {
		f, err := os.CreateTemp("", "pa-bash-*.log")
		if err == nil {
			spill, spillPath = f, f.Name()
			_, _ = f.WriteString(tail.String())
			_ = f.Close()
		}
	}
	if spillPath != "" {
		result.FullOutputPath = &spillPath
	}
	return result, nil
}
func (w *Worker) recordBashResult(command string, r bashOutcome, exclude bool) {
	if w == nil || w.Core == nil {
		return
	}
	w.Mu.Lock()
	defer w.Mu.Unlock()
	if w.Core.Store == nil {
		return
	}
	row := map[string]any{"role": "bashExecution", "command": command, "output": r.Output, "cancelled": r.Cancelled, "truncated": r.Truncated, "timestamp": time.Now().UnixMilli()}
	if r.ExitCode != nil {
		row["exitCode"] = *r.ExitCode
	}
	if r.FullOutputPath != nil {
		row["fullOutputPath"] = *r.FullOutputPath
	}
	if exclude {
		row["excludeFromContext"] = true
	}
	b, _ := json.Marshal(row)
	_, _ = w.Core.Store.PersistEntry("message", map[string]json.RawMessage{"message": b}, NowISO())
}
