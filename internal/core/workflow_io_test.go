package core

import (
	"encoding/json"
	"testing"
)

func TestWorkflowFieldSchemaRequiresValidTypeAndRequired(t *testing.T) {
	for _, input := range []string{
		`{"type":"string"}`,
		`{"required":false}`,
		`{"type":"unknown","required":false}`,
		`{"type":"string","required":null}`,
		`{"type":"string","required":false,"extra":1}`,
	} {
		var field Field
		if err := json.Unmarshal([]byte(input), &field); err == nil {
			t.Errorf("accepted invalid field schema %s", input)
		}
	}
	var field Field
	if err := json.Unmarshal([]byte(`{"type":"integer","required":false,"choices":[18446744073709551615]}`), &field); err != nil {
		t.Fatal(err)
	}
	if err := validateWorkflowChoices("value", field); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowFieldValidationRejectsMissingNullAndExtra(t *testing.T) {
	fields := Fields{"items": {Kind: FieldArray, Required: true}, "ok": {Kind: FieldBoolean, Required: true}}
	if _, err := ParseWorkflowInput(map[string]any{"items": nil}, Fields{"items": {Kind: FieldArray, Required: true}}, fields); err == nil {
		t.Fatal("null accepted as array")
	}
	if _, err := ParseWorkflowOutput(fields, `{"ok":true,"items":[],"extra":0}`); err == nil {
		t.Fatal("extra field accepted")
	}
	if _, err := ParseWorkflowOutput(fields, `{"ok":true}{}`); err == nil {
		t.Fatal("trailing JSON accepted")
	}
}
