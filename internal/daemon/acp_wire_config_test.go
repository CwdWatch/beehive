package daemon

import "testing"

func TestAcpWireConfigValidatesAvailableChoices(t *testing.T) {
	m := PickerModelChoice{"x", "Model", "p"}
	if _, _, err := AcpValidateModelChoice(ModelValue("p", "x"), nil, []PickerModelChoice{m}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AcpValidateModelChoice("missing", nil, []PickerModelChoice{m}); err == nil {
		t.Fatal("accepted missing model")
	}
	if err := AcpValidateThinkingChoice("high", []string{"off", "high"}); err != nil {
		t.Fatal(err)
	}
	if err := AcpValidateThinkingChoice("off", []string{"off"}); err == nil {
		t.Fatal("accepted off-only picker")
	}
}

func TestAcpPickerOptionsFromStateDiscardsMalformedThinkingLevels(t *testing.T) {
	state := map[string]any{
		"model":                   map[string]any{"id": "m", "name": "Model", "provider": "p"},
		"thinkingLevel":           "high",
		"availableThinkingLevels": []any{"off", 3, "high"},
	}
	options := AcpPickerOptionsFromState(state, nil)
	if len(options) != 1 || options[0].ID != "model" {
		t.Fatalf("malformed level list should omit the reasoning picker, got %#v", options)
	}
}
