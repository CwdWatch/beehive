package core

import "testing"

func TestModelsConfigSerdeFieldMatching(t *testing.T) {
	valid := []string{
		`{"Providers": "ignored", "extra": 1, "extra": 2, "providers": {"p": {"BaseUrl": 3, "unknown": 1, "unknown": 2, "models": [{"ID": 3, "id": "m", "cost": {"Input": "ignored"}}]}}}`,
		`{"providers": {"p": {"name": "first"}, "p": {"name": "last"}}}`,
		`{"providers": {"p": {"compat": {"x": 1, "x": 2}, "headers": {"x": "a", "x": "b"}}}}`,
	}
	for _, input := range valid {
		if _, err := ParseModelsConfig(input); err != nil {
			t.Errorf("valid %s: %v", input, err)
		}
	}
	config, err := ParseModelsConfig(valid[0])
	if err != nil || config.Providers["p"].Models[0].ID != "m" || config.Providers["p"].BaseURL != nil {
		t.Fatalf("unknown fields changed config: %#v, %v", config, err)
	}
	config, err = ParseModelsConfig(valid[1])
	if err != nil || *config.Providers["p"].Name != "last" {
		t.Fatalf("duplicate map key: %#v, %v", config, err)
	}
	invalid := []string{
		`{"providers": {}, "providers": {}}`,
		`{"providers": {"p": {"name": "a", "name": "b"}}}`,
		`{"providers": {"p": {"models": [{"id": "a", "id": "b"}]}}}`,
		`{"providers": {"p": {"models": [{"cost": {"input": 1, "input": 2}}]}}}`,
		`{"providers": {"p": {"modelOverrides": {"m": {"name": "a", "name": "b"}}}}}`,
	}
	for _, input := range invalid {
		if _, err := ParseModelsConfig(input); err == nil {
			t.Errorf("accepted duplicate field: %s", input)
		}
	}
}
