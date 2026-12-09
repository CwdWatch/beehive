package models

import "testing"

func TestCompiledModelsReturnsIndependentCopies(t *testing.T) {
	models := CompiledModels()
	if len(models) == 0 {
		t.Fatal("compiled catalog is empty")
	}
	foundCompat := false
	for i, model := range models {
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
	if !foundCompat {
		t.Fatal("catalog copy coverage: no compatibility data")
	}
	source := []Model{{Headers: map[string]string{"X-Test": "original"}}}
	copy := cloneModels(source)
	copy[0].Headers["X-Test"] = "mutated"
	if source[0].Headers["X-Test"] != "original" {
		t.Fatal("caller mutated source headers")
	}
}
