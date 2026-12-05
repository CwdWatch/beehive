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
