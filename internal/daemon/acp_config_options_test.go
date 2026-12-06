package daemon

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestSessionConfigOptionsMatchesPickerContract(t *testing.T) {
	current := &PickerModel{ID: "live", Name: "Live", Provider: "p", Reasoning: false}
	models := []PickerModelChoice{
		{ID: "first", Name: "First", Provider: "p"},
		{ID: "live", Name: "Stale discovery name", Provider: "p"},
		{ID: "other", Name: "Other", Provider: "q"},
	}
	got := SessionConfigOptions(current, "high", []string{"off", "low", "high"}, models)
	want := []SessionConfigOption{
		{ID: "model", Name: "Model", Kind: "select", Category: "model", CurrentValue: `["p","live"]`, Options: []SessionConfigSelectOption{
			{Value: `["p","first"]`, Name: "First (p)"},
			{Value: `["p","live"]`, Name: "Live (p)"},
			{Value: `["q","other"]`, Name: "Other (q)"},
		}},
		{ID: "thought_level", Name: "Reasoning effort", Kind: "select", Category: "thought_level", CurrentValue: "high", Options: []SessionConfigSelectOption{
			{Value: "off", Name: "off"}, {Value: "low", Name: "low"}, {Value: "high", Name: "high"},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SessionConfigOptions() = %#v, want %#v", got, want)
	}
}

func TestConfigOptionDefaultsAndWireShape(t *testing.T) {
	if got := SessionConfigOptions(nil, "off", nil, nil); !reflect.DeepEqual(got, []SessionConfigOption{}) {
		t.Fatalf("no model options = %#v, want empty array", got)
	}
	model := PickerModelFromConnectionState(map[string]any{"id": "m", "provider": "p", "name": 4, "reasoning": "yes"})
	if model == nil || *model != (PickerModel{ID: "m", Provider: "p"}) {
		t.Fatalf("connection metadata defaulting = %#v", model)
	}
	if PickerModelFromConnectionState(map[string]any{"id": "m"}) != nil {
		t.Fatal("accepted metadata without provider")
	}
	options := SessionConfigOptions(model, "off", []string{"off"}, nil)
	encoded, err := json.Marshal(ConfigOptionsValue(options))
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"configOptions":[{"id":"model","name":"Model","type":"select","category":"model","currentValue":"[\"p\",\"m\"]","options":[{"value":"[\"p\",\"m\"]","name":" (p)"}]}]}`
	if string(encoded) != want {
		t.Fatalf("wire value = %s, want %s", encoded, want)
	}
}

func TestPickerWireEdgeCases(t *testing.T) {
	if got := ModelValue("p<&>\u2028", `m\u2029`); got != "[\"p<&>\u2028\",\"m\\\\u2029\"]" {
		t.Fatalf("model value = %q", got)
	}
	encoded, err := json.Marshal(ConfigOptionsValue(AcpPickerOptionsFromState(nil, nil)))
	if err != nil || string(encoded) != `{"configOptions":[]}` {
		t.Fatalf("empty options = %s, %v", encoded, err)
	}
	state := map[string]any{"model": map[string]any{"id": "m", "provider": "p"}, "thinkingLevel": "", "availableThinkingLevels": []any{"high"}}
	options := AcpPickerOptionsFromState(state, nil)
	if options[1].CurrentValue != "" {
		t.Fatalf("empty thinking level = %q", options[1].CurrentValue)
	}
}

func TestSessionConfigOptionsFromModelsUsesDiscoveredIdentity(t *testing.T) {
	current := &PickerModel{ID: "m", Name: "M", Provider: "p"}
	models := []types.Model{{ID: "x", Name: "X", Provider: "q"}}
	got := SessionConfigOptionsFromModels(current, "off", nil, models)
	if len(got) != 1 || len(got[0].Options) != 2 || got[0].Options[0] != (SessionConfigSelectOption{Value: `["q","x"]`, Name: "X (q)"}) {
		t.Fatalf("options from models = %#v", got)
	}
}
