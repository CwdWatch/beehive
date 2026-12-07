package cli

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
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
	if term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	chunks := make(chan []byte)
	done := make(chan struct{})
	cancel := make(chan struct{})
	defer close(cancel)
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
				case <-cancel:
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
	s := strings.TrimSpace(rustLossyUTF8(data))
	if s == "" {
		return nil
	}
	return &s
}

// rustLossyUTF8 replaces each invalid UTF-8 sequence the way Rust does.
func rustLossyUTF8(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var decoded strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 && data[0] >= 0xc2 && data[0] <= 0xf4 {
			width := 2
			if data[0] >= 0xe0 {
				width = 3
			}
			if data[0] >= 0xf0 {
				width = 4
			}
			for size < width && size < len(data) {
				b := data[size]
				if b < 0x80 || b > 0xbf || (size == 1 && ((data[0] == 0xe0 && b < 0xa0) || (data[0] == 0xed && b > 0x9f) || (data[0] == 0xf0 && b < 0x90) || (data[0] == 0xf4 && b > 0x8f))) {
					break
				}
				size++
			}
		}
		decoded.WriteRune(r)
		data = data[size:]
	}
	return decoded.String()
}
