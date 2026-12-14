package ai

import (
	"reflect"
	"testing"
)

func TestParseCodexModelsAndDaybreak(t *testing.T) {
	models, err := ParseCodexModels([]byte(`{"models":[{"slug":"one","visibility":"list","supports_search_tool":true,"priority":1,"available_access_programs":{"cyber":["daybreak_blue"]}},{"slug":"two","visibility":"list","supports_search_tool":false},{"slug":""}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || !models[0].Searchable || !models[0].DaybreakBlue || models[1].Searchable {
		t.Fatalf("unexpected catalog %#v", models)
	}
}

func TestCodexDaybreakWithoutCatalogEntry(t *testing.T) {
	body := BuildCodexRequestBody("uncatalogued", "", nil, nil)
	if !reflect.DeepEqual(body["access_programs"], map[string]string{"cyber": "daybreak_blue"}) {
		t.Fatalf("access programs = %#v", body["access_programs"])
	}
}

func TestParseCodexModelsSkipsNonObjectRows(t *testing.T) {
	models, err := ParseCodexModels([]byte(`{"models":[7,"invalid",null,{"slug":"valid","priority":2}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []CatalogModel{{Slug: "valid", Priority: 2}}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("got %#v, want %#v", models, want)
	}
}

func TestParseCodexModelsRequiresModelsArray(t *testing.T) {
	if _, err := ParseCodexModels([]byte(`{"models":null}`)); err == nil {
		t.Fatal("expected invalid catalog error")
	}
}
