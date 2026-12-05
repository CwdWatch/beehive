package models

import "testing"

func TestCompiledModelsReturnsIndependentCopies(t *testing.T) {
	models := CompiledModels()
	if len(models) == 0 {
		t.Fatal("compiled catalog is empty")
	}
	foundHeaders, foundCompat := false, false
	for i, model := range models {
		if !foundHeaders && len(model.Headers) > 0 {
			for key, value := range model.Headers {
				models[i].Headers[key] = "mutated"
				for _, later := range CompiledModels() {
					if later.Provider == model.Provider && later.ID == model.ID && later.Headers[key] != value {
						t.Fatal("caller mutated shared catalog headers")
					}
				}
				foundHeaders = true
				break
			}
		}
		if !foundCompat && model.Compat != nil && len(model.Compat.Raw.Values) > 0 {
			for key, value := range model.Compat.Raw.Values {
				models[i].Compat.Raw.Values[key] = []byte(`null`)
				for _, later := range CompiledModels() {
					if later.Provider == model.Provider && later.ID == model.ID && string(later.Compat.Raw.Values[key]) != string(value) {
						t.Fatal("caller mutated shared catalog compatibility data")
					}
				}
				foundCompat = true
				break
			}
		}
	}
	if !foundHeaders || !foundCompat {
		t.Fatalf("catalog copy coverage: headers=%v compat=%v", foundHeaders, foundCompat)
	}
}
