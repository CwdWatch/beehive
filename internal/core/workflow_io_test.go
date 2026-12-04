package core

import "testing"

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
