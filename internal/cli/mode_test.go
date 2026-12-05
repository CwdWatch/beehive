package cli

import "testing"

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
