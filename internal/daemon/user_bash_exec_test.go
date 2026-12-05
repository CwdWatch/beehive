package daemon

import (
	"strings"
	"testing"
)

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
	worker.Core.Created = true
	worker.Core.ShutdownRequested = true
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
