package cli

import (
	"os"
	"testing"
)

func TestNullStdinUsesPrintMode(t *testing.T) {
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if got := ResolveAppMode(Args{}, isTerminal(input)); got != AppModePrint {
		t.Fatalf("non-terminal stdin selected %q, want %q", got, AppModePrint)
	}
}

func TestRuntimeConfigFromArgsResolvesSourcesAndCopiesCallerValues(t *testing.T) {
	provider := "openai"
	model := "gpt-test"
	skill := []string{"skills/local", "npm:remote"}
	models := []string{"one"}
	a := Args{Provider: &provider, Model: &model, Skills: skill, Models: &models, Print: true}
	cfg := RuntimeConfigFromArgs(a, "/work", "/agent", nil, AppModePrint, false)
	provider = "changed"
	model = "changed"
	skill[0] = "changed"
	models[0] = "changed"
	if *cfg.Provider != "openai" || *cfg.Model != "gpt-test" || cfg.Skills[0] != "/work/skills/local" || cfg.Skills[1] != "npm:remote" || (*cfg.Models)[0] != "one" {
		t.Fatalf("runtime config did not preserve the parsed values: %#v", cfg)
	}
}
