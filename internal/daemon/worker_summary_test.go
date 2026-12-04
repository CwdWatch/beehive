package daemon

import (
	"strings"
	"testing"
)

func TestCompactActionLabel(t *testing.T) {
	if got := compactActionLabel("  alpha\t beta\n"); got != "alpha beta" {
		t.Fatalf("got %q", got)
	}
	input := strings.Repeat("界", 157) + "   tail"
	got := compactActionLabel(input)
	if want := strings.Repeat("界", 157) + "..."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
