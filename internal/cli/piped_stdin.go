package cli

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

const StdinIdleTimeoutMsEnv = "BEEHIVE_STDIN_TIMEOUT_MS"
const defaultStdinIdleTimeoutMs uint64 = 250
const maxStdinIdleTimeoutMs uint64 = 30000

// ResolveStdinIdleTimeoutMs resolves the no-input window, clamping to 30 seconds.
func ResolveStdinIdleTimeoutMs(raw string, present bool) uint64 {
	if !present || raw == "" {
		return defaultStdinIdleTimeoutMs
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return defaultStdinIdleTimeoutMs
	}
	if n > maxStdinIdleTimeoutMs {
		return maxStdinIdleTimeoutMs
	}
	return n
}

// ReadPipedStdin returns piped input, giving up after a period without data.
func ReadPipedStdin(idleTimeoutMs uint64) *string {
	if idleTimeoutMs == 0 {
		return nil
	}
	if info, err := os.Stdin.Stat(); err != nil || (info.Mode()&os.ModeCharDevice != 0) {
		return nil
	}
	chunks := make(chan []byte)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := bufio.NewReader(os.Stdin)
		b := make([]byte, 8192)
		for {
			n, err := r.Read(b)
			if n > 0 {
				part := append([]byte(nil), b[:n]...)
				select {
				case chunks <- part:
				case <-done:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	var data []byte
	timer := time.NewTimer(time.Duration(idleTimeoutMs) * time.Millisecond)
	defer timer.Stop()
	expired := false
loop:
	for {
		select {
		case b := <-chunks:
			data = append(data, b...)
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(time.Duration(idleTimeoutMs) * time.Millisecond)
		case <-done:
			break loop
		case <-timer.C:
			expired = true
			break loop
		}
	}
	if expired {
		_, _ = io.WriteString(os.Stderr, "stdin did not close within "+strconv.FormatUint(idleTimeoutMs, 10)+"ms; continuing without waiting for more piped input\n")
	}
	s := strings.TrimSpace(strings.ToValidUTF8(string(data), "�"))
	if s == "" {
		return nil
	}
	return &s
}
