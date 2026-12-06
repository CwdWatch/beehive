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
	if len(a.Diagnostics) != 1 || a.Diagnostics[0].Message != "--autonomous-max-turns must be a positive integer between 1 and u32::MAX (4294967295)" {
		t.Fatalf("diagnostics: %#v", a.Diagnostics)
	}
}

func TestParseArgsPositiveIntegerAllowsLeadingPlus(t *testing.T) {
	a := ParseArgs([]string{"--autonomous-max-turns", "+3"})
	if len(a.Diagnostics) != 0 || a.AutonomousMaxTurns == nil || *a.AutonomousMaxTurns != 3 {
		t.Fatalf("unexpected parse: %#v", a)
	}
}

func TestParseArgsMissingRequiredValueContinues(t *testing.T) {
	a := ParseArgs([]string{"--mode", "--verbose", "--provider"})
	if !a.Verbose || len(a.Diagnostics) != 2 || a.Diagnostics[0].Message != "--mode requires a value" || a.Diagnostics[1].Message != "--provider requires a value" {
		t.Fatalf("unexpected parse: %#v", a)
	}
}

func TestParseArgsRemovedListModelsConsumesSearch(t *testing.T) {
	a := ParseArgs([]string{"--list-models", "search", "message"})
	if len(a.Messages) != 1 || a.Messages[0] != "message" || len(a.Diagnostics) != 1 {
		t.Fatalf("unexpected parse: %#v", a)
	}
}

func TestParseArgsMissingAutonomousValueEnablesAutonomous(t *testing.T) {
	a := ParseArgs([]string{"--autonomous-max-turns"})
	if !a.Autonomous || len(a.Diagnostics) != 1 {
		t.Fatalf("unexpected parse: %#v", a)
	}
}
