package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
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
	if strings.HasSuffix(s, "\n") {
		lines = lines[:len(lines)-1]
	}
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

type bashCapture struct {
	worker    *Worker
	stream    bool
	mu        sync.Mutex
	tail      strings.Builder
	total     int
	spill     *os.File
	spillPath string
}

type bashStreamWriter struct {
	capture *bashCapture
	decoder StreamingUtf8
}

func (w *bashStreamWriter) Write(data []byte) (int, error) {
	w.capture.addText(w.decoder.DecodeChunk(data))
	return len(data), nil
}
func (w *bashStreamWriter) Flush() { w.capture.addText(w.decoder.Flush()) }

func (c *bashCapture) addText(raw string) {
	text := sanitizeBashOutput(raw)
	c.mu.Lock()
	defer c.mu.Unlock()
	if text == "" {
		return
	}
	c.total += len(text)
	if c.spill == nil && c.total > DefaultBashMaxBytes {
		if f, err := os.CreateTemp("", "pa-bash-*.log"); err == nil {
			c.spill, c.spillPath = f, f.Name()
			_, _ = f.WriteString(c.tail.String())
		}
	}
	if c.spill != nil {
		_, _ = c.spill.WriteString(text)
	}
	c.tail.WriteString(text)
	if c.tail.Len() > StreamBashMaxBytes {
		kept := tailBashBytes(c.tail.String(), StreamBashMaxBytes)
		c.tail.Reset()
		c.tail.WriteString(kept)
	}
	if c.stream {
		c.worker.emitEngineWorkerEvent(map[string]any{"type": "bash_output", "chunk": text})
	}
}

func (w *Worker) HandleExecuteBash(payload json.RawMessage) DaemonResponse {
	const c = "execute_bash"
	if err := w.requireCreated(c); err != nil {
		return responseFailure(nil, c, err.Error(), nil)
	}
	var p struct {
		Command   *string `json:"command"`
		Exclude   bool    `json:"excludeFromContext"`
		Transient bool    `json:"transient"`
		RunID     *string `json:"runId"`
	}
	if json.Unmarshal(payload, &p) != nil || p.Command == nil {
		return responseFailure(nil, c, "execute_bash requires a command", nil)
	}
	command := *p.Command
	admission, err := w.admitStreamedBash()
	if err != nil {
		return responseFailure(nil, c, err.Error(), nil)
	}
	identity := map[string]any{}
	if p.Transient {
		identity["transient"] = true
	}
	if p.RunID != nil {
		identity["runId"] = *p.RunID
	}
	start := map[string]any{"type": "bash_start", "command": command, "excludeFromContext": p.Exclude}
	for k, v := range identity {
		start[k] = v
	}
	w.emitEngineWorkerEvent(start)
	go func() {
		defer admission.bash.Release()
		result, err := w.runUserBash(admission.ctx, command, true)
		if !p.Transient {
			err = errors.Join(err, w.recordBashResult(admission.origin, command, result, p.Exclude))
		}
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
		Command *string `json:"command"`
	}
	if json.Unmarshal(payload, &p) != nil || p.Command == nil {
		return responseFailure(nil, c, "execute_bash_and_wait requires a command", nil)
	}
	command := *p.Command
	admission, err := w.admitAwaitedBash()
	if err != nil {
		return responseFailure(nil, c, err.Error(), nil)
	}
	defer admission.run.Close()
	result, err := w.runUserBash(admission.run.Context, command, false)
	if err != nil {
		return responseFailure(nil, c, err.Error(), nil)
	}
	if err := w.recordBashResult(admission.origin, command, result, false); err != nil {
		return responseFailure(nil, c, fmt.Sprintf("Bash completed, but its result could not be saved: %v", err), nil)
	}
	return responseSuccess(nil, c, result)
}
func (w *Worker) runUserBash(ctx context.Context, command string, stream bool) (bashOutcome, error) {
	cwd := w.coreSnapshot().CWD
	if _, err := os.Stat(cwd); err != nil {
		return bashOutcome{}, fmt.Errorf("Working directory does not exist: %s\nCannot execute bash commands.", cwd)
	}
	settings := core.CreateSettingsManager(cwd, w.Config.AgentDir).Settings()
	resolved := command
	if prefix := settings.ShellCommandPrefixOverride(); prefix != nil && *prefix != "" {
		resolved = *prefix + "\n" + command
	}
	shell, e := core.GetShellConfig(settings.ShellPathOverride())
	if e != nil {
		return bashOutcome{}, e
	}
	cmd := exec.Command(shell.Shell, append(shell.Args, resolved)...)
	cmd.Dir = cwd
	core.SetNewProcessGroup(cmd)
	capture := &bashCapture{worker: w, stream: stream}
	stdoutWriter := &bashStreamWriter{capture: capture}
	stderrWriter := &bashStreamWriter{capture: capture}
	cmd.Stdout = stdoutWriter
	cmd.Stderr = stderrWriter
	cmd.WaitDelay = 100 * time.Millisecond
	if e = cmd.Start(); e != nil {
		return bashOutcome{}, e
	}
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-wait:
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = core.KillProcessGroupOrPID(cmd.Process.Pid, cmd.Process.Pid, core.SignalKill)
			_ = cmd.Process.Kill()
		}
		waitErr = <-wait
	}
	stdoutWriter.Flush()
	stderrWriter.Flush()
	if capture.spill != nil {
		_ = capture.spill.Close()
	}
	tail := capture.tail.String()
	spillPath := capture.spillPath
	text, trunc := truncateBashTail(tail)
	result := bashOutcome{Output: text, Cancelled: ctx.Err() != nil, Truncated: trunc}
	if !result.Cancelled {
		code := 0
		if waitErr != nil {
			if x, ok := waitErr.(*exec.ExitError); ok {
				code = x.ExitCode()
				if status, ok := x.Sys().(syscall.WaitStatus); ok && status.Signaled() {
					code = 128 + int(status.Signal())
				}
			} else if waitErr != exec.ErrWaitDelay {
				return result, waitErr
			}
		}
		result.ExitCode = &code
	}
	if trunc && spillPath == "" {
		f, err := os.CreateTemp("", "pa-bash-*.log")
		if err == nil {
			spillPath = f.Name()
			_, _ = f.WriteString(tail)
			_ = f.Close()
		}
	}
	if spillPath != "" {
		result.FullOutputPath = &spillPath
	}
	return result, nil
}

type bashOrigin struct {
	replacementGeneration uint64
	sessionGeneration     string
	store                 *SessionFile
}

type streamedBashAdmission struct {
	ctx    context.Context
	bash   *UserBash
	origin bashOrigin
}

type awaitedBashAdmission struct {
	run    *AwaitedBashRun
	origin bashOrigin
}

func (w *Worker) recordBashResult(origin bashOrigin, command string, r bashOutcome, exclude bool) error {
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
	body, err := json.Marshal(row)
	if err != nil {
		return err
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	return loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Generation != origin.sessionGeneration || session.Store != origin.store || (w.replacement.Load() == nil && w.replacementGeneration.Load() != origin.replacementGeneration) {
			return errEngineSessionReplaced
		}
		if session.Store == nil {
			return nil
		}
		_, err := session.Store.PersistEntry("message", map[string]json.RawMessage{"message": body}, NowISO())
		return err
	})
}

// Admission shares the session loop with close: accepted cancellation tokens are visible to shutdown.
func (w *Worker) admitStreamedBash() (*streamedBashAdmission, error) {
	loop, release := w.acquireSessionLoop()
	defer release()
	var admitted *streamedBashAdmission
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created {
			return fmt.Errorf("Session is still initializing")
		}
		if session.ShutdownRequested {
			return fmt.Errorf("Session is shutting down")
		}
		if w.replacement.Load() != nil {
			return errEngineSessionReplaced
		}
		if w.userBash == nil {
			w.userBash = NewUserBash()
		}
		ctx, ok := w.userBash.Claim()
		if !ok {
			return fmt.Errorf("A bash command is already running")
		}
		admitted = &streamedBashAdmission{ctx: ctx, bash: w.userBash, origin: bashOrigin{replacementGeneration: w.replacementGeneration.Load(), sessionGeneration: session.Generation, store: session.Store}}
		return nil
	})
	return admitted, err
}

func (w *Worker) admitAwaitedBash() (*awaitedBashAdmission, error) {
	loop, release := w.acquireSessionLoop()
	defer release()
	var admitted *awaitedBashAdmission
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || !session.Created {
			return fmt.Errorf("Session is still initializing")
		}
		if session.ShutdownRequested {
			return fmt.Errorf("Session is shutting down")
		}
		if w.replacement.Load() != nil {
			return errEngineSessionReplaced
		}
		if w.userBash == nil {
			w.userBash = NewUserBash()
		}
		admitted = &awaitedBashAdmission{run: w.userBash.BeginAwaited(), origin: bashOrigin{replacementGeneration: w.replacementGeneration.Load(), sessionGeneration: session.Generation, store: session.Store}}
		return nil
	})
	return admitted, err
}
