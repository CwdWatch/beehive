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
