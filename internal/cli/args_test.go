package cli

import "testing"

func TestParseArgsPreservesResumeAndEndOfOptionsRules(t *testing.T) {
	a := ParseArgs([]string{"--resume", "--verbose", "--", "-x", "--mode"})
	if !a.ResumeBare || !a.Verbose || len(a.Messages) != 2 || a.Messages[0] != "-x" {
		t.Fatalf("unexpected parse: %#v", a)
	}
	b := ParseArgs([]string{"--resume=abc"})
	if b.Resume == nil || *b.Resume != "abc" {
		t.Fatalf("resume selector: %#v", b)
	}
}
func TestParseArgsValidatesAutonomousIntegers(t *testing.T) {
	a := ParseArgs([]string{"--autonomous-max-turns", "0"})
	if len(a.Diagnostics) != 1 || a.Diagnostics[0].Message != "--autonomous-max-turns must be a positive integer between 1 and u32.MAX (4294967295)" {
		t.Fatalf("diagnostics: %#v", a.Diagnostics)
	}
}
