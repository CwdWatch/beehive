package core

import "testing"

func TestGoalBudgetParsing(t *testing.T) {
	c, e := ParseGoalCommand("--budget 5000 ship it")
	if e != nil || c.Objective != "ship it" || c.TokenBudget == nil || *c.TokenBudget != 5000 {
		t.Fatalf("%#v %v", c, e)
	}
	if _, e = ParseGoalCommand("--budget 0 no"); e == nil {
		t.Fatal("zero budget accepted")
	}
}
func TestAutonomousBudgetParsing(t *testing.T) {
	c, e := ParseAutonomousCommand("on --max-turns 5 --max-tokens 1,000")
	if e != nil || c.Config.MaxTurns == nil || *c.Config.MaxTurns != 5 || *c.Config.MaxTokens != 1000 || *c.Config.MaxContinuations != UnlimitedAutonomousLimit {
		t.Fatalf("%#v %v", c, e)
	}
}
