package core

import (
	"strings"
	"testing"
)

func TestInboxSafeFieldRustPreviewParity(t *testing.T) {
	input := strings.Repeat("λ", 199) + "\n" + "tail"
	want := strings.Repeat("λ", 199) + `\n` + "…"
	if got := inboxSafeField(input, 200); got != want {
		t.Fatalf("preview = %q, want %q", got, want)
	}
	if got, want := inboxSafeField("\t\r\x00\x1b\u202e", -1), `\t\r\u{0}\u{1b}\u{202e}`; got != want {
		t.Fatalf("escaping = %q, want %q", got, want)
	}
	if got, want := inboxSafeField(strings.Repeat("λ", 64), 64), strings.Repeat("λ", 64); got != want {
		t.Fatalf("exact limit = %q, want %q", got, want)
	}
}
