package core

import (
	"strings"
	"testing"
)

func TestHeadTailBufferKeepsHeadAndTail(t *testing.T) {
	var b HeadTailBuffer
	b.Push("0123456789", 8)
	got := b.Finish(8)
	if got != "012345\n[... 2 chars omitted ...]\n89" {
		t.Fatalf("got %q", got)
	}
}
func TestAppendTruncatedExactFillCountsLaterRemainder(t *testing.T) {
	var b strings.Builder
	truncated := false
	chars := 0
	AppendTruncated(&b, &truncated, &chars, "abc", 3)
	AppendTruncated(&b, &truncated, &chars, "d", 3)
	if b.String() != "abc" || !truncated || chars != 3 {
		t.Fatalf("buffer=%q truncated=%v chars=%d", b.String(), truncated, chars)
	}
}
func TestHeadTailBufferUnicodeFrameSemantics(t *testing.T) {
	var b HeadTailBuffer
	b.Push("あいう", 4)
	b.Push("えおかき", 4)
	got := b.Finish(4)
	if got != "あいう\n[... 3 chars omitted ...]\nき" {
		t.Fatalf("got %q", got)
	}
}
