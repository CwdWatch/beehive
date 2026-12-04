package core

import "testing"

func TestAnsiToHTMLStylesAndEscapes(t *testing.T) {
	got := AnsiToHTML("<x> \x1b[1;38;5;196mred\x1b[0m &")
	want := "&lt;x&gt; <span style=\"color:#ff0000;font-weight:bold\">red</span> &amp;"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
