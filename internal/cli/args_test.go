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

func TestRepeatedNumericFlagInvalidValueClearsPreviousValue(t *testing.T) {
	flags := []struct {
		name    string
		present func(Args) bool
	}{
		{"--goal-token-budget", func(a Args) bool { return a.GoalTokenBudget != nil }},
		{"--autonomous-gate-retries", func(a Args) bool { return a.AutonomousGateRetries != nil }},
		{"--autonomous-gate-timeout-ms", func(a Args) bool { return a.AutonomousGateTimeoutMs != nil }},
		{"--autonomous-max-continuations", func(a Args) bool { return a.AutonomousMaxContinuations != nil }},
		{"--autonomous-max-turns", func(a Args) bool { return a.AutonomousMaxTurns != nil }},
		{"--autonomous-max-tokens", func(a Args) bool { return a.AutonomousMaxTokens != nil }},
		{"--autonomous-timeout-ms", func(a Args) bool { return a.AutonomousTimeoutMs != nil }},
	}
	for _, flag := range flags {
		t.Run(flag.name, func(t *testing.T) {
			invalid := ParseArgs([]string{"--goal", "objective", flag.name, "3", flag.name, "0"})
			if flag.present(invalid) || len(invalid.Diagnostics) != 1 {
				t.Fatalf("invalid value: %#v", invalid)
			}
			missing := ParseArgs([]string{"--goal", "objective", flag.name, "3", flag.name})
			if !flag.present(missing) || len(missing.Diagnostics) != 1 {
				t.Fatalf("missing value: %#v", missing)
			}
		})
	}
}

func TestInvalidOptionValuesPreserveLiteralQuotesInDiagnostics(t *testing.T) {
	cases := []struct{ flag, want string }{
		{"--mode", `Invalid --mode "bad"value". Valid values: text, json, rpc, acp, daemon`},
		{"--thinking", `Invalid thinking level "bad"value". Valid values: off, minimal, low, medium, high, xhigh, max`},
	}
	for _, tc := range cases {
		t.Run(tc.flag, func(t *testing.T) {
			a := ParseArgs([]string{tc.flag, `bad"value`})
			if len(a.Diagnostics) != 1 || !a.Diagnostics[0].IsError || a.Diagnostics[0].Message != tc.want {
				t.Fatalf("diagnostics: %#v", a.Diagnostics)
			}
		})
	}
}
