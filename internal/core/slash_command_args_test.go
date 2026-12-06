package core

import (
	"slices"
	"testing"
)

func TestGoalBudgetParsing(t *testing.T) {
	c, e := ParseGoalCommand("--budget 5000 ship it")
	if e != nil || c.Objective != "ship it" || c.TokenBudget == nil || *c.TokenBudget != 5000 {
		t.Fatalf("%#v %v", c, e)
	}
	if _, e = ParseGoalCommand("--budget 0 no"); e == nil {
		t.Fatal("zero budget accepted")
	}
}
func TestAutonomousGatePreservesQuotedArguments(t *testing.T) {
	command, err := ParseAutonomousCommand(`on --gate "go test ./..." --gate='go vet ./...'`)
	if err != nil {
		t.Fatal(err)
	}
	if command.Config.Gates == nil || !slices.Equal(command.Config.Gates.Commands, []string{"go test ./...", "go vet ./..."}) {
		t.Fatalf("unexpected gates: %+v", command.Config.Gates)
	}
}

func TestAutonomousBudgetParsing(t *testing.T) {
	c, e := ParseAutonomousCommand("on --max-turns 5 --max-tokens 1,000")
	if e != nil || c.Config.MaxTurns == nil || *c.Config.MaxTurns != 5 || *c.Config.MaxTokens != 1000 || *c.Config.MaxContinuations != UnlimitedAutonomousLimit {
		t.Fatalf("%#v %v", c, e)
	}
}
