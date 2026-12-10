package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserBashReportsSignalExitCode(t *testing.T) {
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{AgentDir: dir}, nil)
	w.Core.CWD = dir
	result, err := w.runUserBash(context.Background(), "kill -TERM $$", false)
	if err != nil || result.ExitCode == nil || *result.ExitCode != 143 || result.Cancelled {
		t.Fatalf("signaled shell: %+v, %v", result, err)
	}
}

func TestSanitizeBashOutput(t *testing.T) {
	got := sanitizeBashOutput("\x1b[31mred\x1b[0m\r\x00ok\n")
	if got != "redok\n" {
		t.Fatalf("sanitize: %q", got)
	}
}
func TestTruncateBashTail(t *testing.T) {
	input := strings.Repeat("a", DefaultBashMaxBytes) + "\nkeep"
	got, truncated := truncateBashTail(input)
	if !truncated || got != "keep" {
		t.Fatalf("tail = %q, %v", got, truncated)
	}
	plain := "a\nb"
	got, truncated = truncateBashTail(plain)
	if truncated || got != plain {
		t.Fatalf("plain = %q, %v", got, truncated)
	}
}
func TestBashStreamWriterPreservesSplitUTF8(t *testing.T) {
	capture := &bashCapture{}
	writer := &bashStreamWriter{capture: capture}
	_, _ = writer.Write([]byte{0xe2, 0x82})
	_, _ = writer.Write([]byte{0xac})
	writer.Flush()
	if got := capture.tail.String(); got != "€" {
		t.Fatalf("decoded output = %q", got)
	}
}

func TestBashAdmissionRejectsShutdown(t *testing.T) {
	worker := &Worker{Core: NewSessionCore("test"), userBash: NewUserBash()}
	setCreatedForTest(worker)
	worker.lockCore()
	worker.Core.ShutdownRequested = true
	worker.unlockCore()
	if _, err := worker.admitStreamedBash(); err == nil || err.Error() != "Session is shutting down" {
		t.Fatalf("streamed admission error = %v", err)
	}
	if _, err := worker.admitAwaitedBash(); err == nil || err.Error() != "Session is shutting down" {
		t.Fatalf("awaited admission error = %v", err)
	}
	if worker.userBash.IsRunning() {
		t.Fatal("rejected admission left bash running")
	}
}

func TestUserBashDropsSettledCancellationHandles(t *testing.T) {
	bash := NewUserBash()
	if _, ok := bash.Claim(); !ok {
		t.Fatal("claim failed")
	}
	bash.Release()
	run := bash.BeginAwaited()
	run.Close()
	bash.mu.Lock()
	count := len(bash.cancels)
	bash.mu.Unlock()
	if count != 0 {
		t.Fatalf("retained %d settled cancellation handles", count)
	}
}

func TestTruncateBashTailIgnoresTrailingNewlineForLineCount(t *testing.T) {
	input := strings.Repeat("x\n", DefaultBashMaxLines)
	got, truncated := truncateBashTail(input)
	if truncated || got != input {
		t.Fatalf("tail = %q, truncated=%v", got, truncated)
	}
}

func TestBashCaptureSpillsFullOutputAndBoundsTail(t *testing.T) {
	input := strings.Repeat("x", DefaultBashMaxBytes+1)
	capture := &bashCapture{}
	capture.addText(input)
	if capture.spill == nil || capture.spillPath == "" {
		t.Fatal("large output did not spill")
	}
	defer func() {
		_ = capture.spill.Close()
		_ = os.Remove(capture.spillPath)
	}()
	if err := capture.spill.Close(); err != nil {
		t.Fatal(err)
	}
	full, err := os.ReadFile(capture.spillPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(full) != input {
		t.Fatal("spill did not preserve full output")
	}
	if got, want := capture.tail.String(), tailBashBytes(input, StreamBashMaxBytes); got != want {
		t.Fatalf("tail = %d bytes, want %d", len(got), len(want))
	}
}

func TestExecuteBashAndWaitRejectsMissingCWD(t *testing.T) {
	worker := &Worker{Core: NewSessionCore("bash-session")}
	setCreatedForTest(worker)
	worker.Core.CWD = filepath.Join(t.TempDir(), "missing")
	response := worker.HandleExecuteBashAndWait(json.RawMessage(`{"command":"pwd"}`))
	wantError := "Working directory does not exist: " + worker.Core.CWD + "\nCannot execute bash commands."
	if response.Success || response.Error == nil || *response.Error != wantError {
		t.Fatalf("response = %+v", response)
	}
}

func TestExecuteBashAndWaitAcceptsEmptyCommand(t *testing.T) {
	worker := &Worker{Core: NewSessionCore("bash-session")}
	setCreatedForTest(worker)
	worker.Core.CWD = t.TempDir()
	response := worker.HandleExecuteBashAndWait(json.RawMessage(`{"command":""}`))
	if !response.Success || response.Error != nil {
		t.Fatalf("response = %+v", response)
	}
}
