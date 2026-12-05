package daemon

import (
	"errors"
	"reflect"
	"testing"
)

type catalogOps struct {
	models, available []CatalogModel
	readyErr          error
	logins, idLookups map[string]int
	emptyIDs          bool
}

func (o *catalogOps) RequireCreated(command string) error {
	if command != "get_model_catalog" {
		panic(command)
	}
	return o.readyErr
}
func (o *catalogOps) AllModels() []CatalogModel       { return o.models }
func (o *catalogOps) AvailableModels() []CatalogModel { return o.available }
func (o *catalogOps) DaybreakTarget(model CatalogModel) bool {
	return model.ID == "one" || model.ID == "two"
}
func (o *catalogOps) DaybreakLogin(provider string) (string, bool) {
	o.logins[provider]++
	return provider + "-token", true
}
func (o *catalogOps) DaybreakModelIDs(token string) []string {
	provider := token[:len(token)-6]
	o.idLookups[provider]++
	if o.emptyIDs {
		return nil
	}
	return []string{"one", "two", "hidden"}
}

func TestHandleGetModelCatalogFiltersOrdersAndMemoizesBadges(t *testing.T) {
	models := []CatalogModel{
		{Provider: "z", ID: "two"}, {Provider: "a", ID: "one"},
		{Provider: "z", ID: "hidden"}, {Provider: "a", ID: "two"},
	}
	ops := &catalogOps{models: models, available: models, logins: map[string]int{}, idLookups: map[string]int{}}
	handler := ModelCatalogHandler{Operations: ops, Policy: SessionModelOverride([]string{"a/one", "z/two", "a/two", "z/hidden"}, true)}
	reply := handler.HandleGetModelCatalog()
	if reply["success"] != true {
		t.Fatalf("reply = %#v", reply)
	}
	data := reply["data"].(map[string]any)
	var got []string
	for _, raw := range data["models"].([]any) {
		model := raw.(map[string]any)
		got = append(got, model["provider"].(string)+"/"+model["id"].(string))
	}
	if want := []string{"a/one", "a/two", "z/hidden", "z/two"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %v, want %v", got, want)
	}
	if want := []any{"a", "z"}; !reflect.DeepEqual(data["configuredProviders"], want) {
		t.Fatalf("providers = %#v", data["configuredProviders"])
	}
	if want := []string{"a/one", "a/two", "z/two"}; !reflect.DeepEqual(data["daybreakBlueModels"], want) {
		t.Fatalf("badges = %#v", data["daybreakBlueModels"])
	}
	if !reflect.DeepEqual(ops.logins, map[string]int{"a": 1, "z": 1}) || !reflect.DeepEqual(ops.idLookups, map[string]int{"a": 1, "z": 1}) {
		t.Fatalf("login calls=%v lookup calls=%v", ops.logins, ops.idLookups)
	}
}

func TestHandleGetModelCatalogEmptyBadgeMatches(t *testing.T) {
	models := []CatalogModel{{Provider: "p", ID: "one"}}
	ops := &catalogOps{models: models, available: models, logins: map[string]int{}, idLookups: map[string]int{}, emptyIDs: true}
	reply := (&ModelCatalogHandler{Operations: ops}).HandleGetModelCatalog()
	data := reply["data"].(map[string]any)
	if badges := data["daybreakBlueModels"]; !reflect.DeepEqual(badges, []string{}) {
		t.Fatalf("badges = %#v, want empty array", badges)
	}
}

func TestHandleGetModelCatalogRequireCreatedAndEmptyAllowlist(t *testing.T) {
	ops := &catalogOps{models: []CatalogModel{{Provider: "p", ID: "m"}}, available: []CatalogModel{{Provider: "p", ID: "m"}}, readyErr: errors.New("not created"), logins: map[string]int{}, idLookups: map[string]int{}}
	reply := (&ModelCatalogHandler{Operations: ops}).HandleGetModelCatalog()
	if reply["error"] != "not created" {
		t.Fatalf("reply = %#v", reply)
	}
	ops.readyErr = nil
	reply = (&ModelCatalogHandler{Operations: ops, Policy: DaemonAllowlist{Kind: AllowlistSelected}}).HandleGetModelCatalog()
	data := reply["data"].(map[string]any)
	if models := data["models"].([]any); len(models) != 0 {
		t.Fatalf("models = %#v", models)
	}
	if providers := data["configuredProviders"].([]any); len(providers) != 0 {
		t.Fatalf("providers = %#v", providers)
	}
	if badges := data["daybreakBlueModels"]; !reflect.DeepEqual(badges, []string{}) {
		t.Fatalf("badges = %#v, want empty array", badges)
	}
}
