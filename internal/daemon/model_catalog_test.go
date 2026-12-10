package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

func TestWorkerAvailableModelsUsesGlobalPolicyAndWireEnvelope(t *testing.T) {
	dir := t.TempDir()
	worker := NewWorker(WorkerConfig{AgentDir: dir}, &ScriptedEngine{})
	worker.Core.Created = true
	worker.Core.CWD = dir
	files := map[string]string{
		"settings.json": `{"allowedModels":["openai/allowed"]}`,
		"models.json":   `{"providers":{"openai":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"test-key","models":[{"id":"allowed","name":"Allowed"},{"id":"hidden","name":"Hidden"}]}}}`,
	}
	for name, contents := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	response := worker.HandleGetAvailableModels()
	if !response.Success {
		t.Fatal(responseError(response))
	}
	data, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var choices struct {
		Models []PickerModelChoice `json:"models"`
	}
	if err := json.Unmarshal(data, &choices); err != nil {
		t.Fatal(err)
	}
	if len(choices.Models) != 1 || choices.Models[0].ID != "allowed" {
		t.Fatalf("available models: %s", data)
	}
}

func TestWorkerModelCatalogReadsModelsAddedAfterStartup(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir}, engine)
	worker.Core.Created = true
	worker.Core.CWD = dir
	config := `{"providers":{"openai":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"test-key","models":[{"id":"added","name":"Added"}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	response := worker.HandleGetModelCatalog()
	if !response.Success {
		t.Fatal(responseError(response))
	}
	data, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		ConfiguredProviders []string `json:"configuredProviders"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(catalog.ConfiguredProviders, "openai") {
		t.Fatalf("newly configured provider not in picker: %v", catalog.ConfiguredProviders)
	}
}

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
func (o *catalogOps) DaybreakLogin(model CatalogModel) (string, bool) {
	o.logins[model.Provider]++
	return model.Provider + "-token", true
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

func TestCatalogDaybreakUsesCandidateModel(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "candidate-key")
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	ops := workerCatalogOperations{engine: engine}
	candidate := catalogModels([]types.Model{{Provider: "openai", ID: "candidate", Api: ai.APIOpenAICodexResponses}})[0]
	if !ops.DaybreakTarget(candidate) {
		t.Fatal("Codex candidate was not recognized")
	}
	if token, ok := ops.DaybreakLogin(candidate); !ok || token != "candidate-key" {
		t.Fatalf("candidate login = %q, %v", token, ok)
	}
	candidate.model.BaseURL = "https://example.invalid"
	if ops.DaybreakTarget(candidate) {
		t.Fatal("custom endpoint recognized as first-party Codex")
	}
}
