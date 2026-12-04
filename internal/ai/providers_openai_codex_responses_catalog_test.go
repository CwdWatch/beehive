package ai

import "testing"

func TestParseCodexModelsAndDaybreak(t *testing.T) {
	models, err := ParseCodexModels([]byte(`{"models":[{"slug":"one","visibility":"list","supports_search_tool":true,"priority":1,"available_access_programs":{"cyber":["daybreak_blue"]}},{"slug":"two","visibility":"list","supports_search_tool":false},{"slug":""}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || !models[0].Searchable || !models[0].DaybreakBlue || models[1].Searchable {
		t.Fatalf("unexpected catalog %#v", models)
	}
	body := map[string]any{"model": "one"}
	ApplyDaybreak(body, models[0].DaybreakBlue)
	if _, ok := body["access_programs"]; !ok {
		t.Fatal("missing daybreak access program")
	}
}
