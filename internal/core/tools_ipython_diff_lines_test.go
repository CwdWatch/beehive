package core

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestDiffLinesPreservesSeparatorsAndCommonTokens(t *testing.T) {
	got := diffLines("same\r\nold\n", "same\r\nnew\n")
	want := []diffPart{
		{value: "same\r\n"},
		{value: "old\n", removed: true},
		{value: "new\n", added: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("diffLines() = %#v, want %#v", got, want)
	}
}

func TestDiffLinesFallsBackToWholeBlockAtComponentLimit(t *testing.T) {
	var oldText, newText strings.Builder
	for i := 0; i < 600; i++ {
		fmt.Fprintf(&oldText, "old-%d\n", i)
		fmt.Fprintf(&newText, "new-%d\n", i)
	}
	got := diffLines(oldText.String(), newText.String())
	want := []diffPart{
		{value: oldText.String(), removed: true},
		{value: newText.String(), added: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bounded diff did not return whole-block replacement; got %d parts", len(got))
	}
}

func TestGenerateDiffStringSaturatesStartLineForWidth(t *testing.T) {
	var oldLines, wantLines []string
	for i := 0; i < 10; i++ {
		oldLines = append(oldLines, fmt.Sprintf("line-%d", i))
		wantLines = append(wantLines, fmt.Sprintf("-%2d line-%d", i, i))
	}
	got := generateDiffString(strings.Join(oldLines, "\n"), "", 0, 0)
	want := strings.Join(wantLines, "\n")
	if got != want {
		t.Fatalf("generateDiffString() = %q, want %q", got, want)
	}
}
