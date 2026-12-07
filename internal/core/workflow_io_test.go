package core

import (
	"encoding/json"
	"testing"
)

func TestWorkflowFieldSerializationPreservesEmptyChoices(t *testing.T) {
	var field Field
	if err := json.Unmarshal([]byte(`{"type":"string","required":false,"choices":[]}`), &field); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(field)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"type":"string","required":false,"choices":[]}` {
		t.Fatalf("empty choices lost on serialization: %s", got)
	}
	var roundTrip Field
	if err := json.Unmarshal(got, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if err := ValidateFields("input", Fields{"value": roundTrip}, map[string]any{"value": "anything"}); err == nil {
		t.Fatal("empty choices must reject every value")
	}
}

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

func TestWorkflowIntegerRejectsFloatingPointInput(t *testing.T) {
	fields := Fields{"count": {Kind: FieldInteger, Required: true}}
	if _, err := ParseWorkflowInput(map[string]any{"count": float64(1)}, fields, nil); err == nil {
		t.Fatal("accepted floating-point input as integer")
	}
	if _, err := ParseWorkflowOutput(fields, `{"count":1.0}`); err == nil {
		t.Fatal("accepted floating-point output as integer")
	}
}

func TestWorkflowOutputPreservesLargeIntegers(t *testing.T) {
	fields := Fields{
		"count":  {Kind: FieldInteger, Required: true, Choices: []any{json.Number("9007199254740993")}},
		"nested": {Kind: FieldObject, Required: true},
	}
	got, err := ParseWorkflowOutput(fields, `{"count":9007199254740993,"nested":{"items":[18446744073709551615]}}`)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"count":9007199254740993,"nested":{"items":[18446744073709551615]}}`
	if string(encoded) != want {
		t.Fatalf("output = %s, want %s", encoded, want)
	}
}

func TestWorkflowMemoryOutputRejectsOutOfRangeNestedNumber(t *testing.T) {
	fields := Fields{
		"assessment":      {Kind: FieldString, Required: true},
		"changes":         {Kind: FieldArray, Required: true},
		"cleanedMemories": {Kind: FieldArray, Required: true},
	}
	_, err := ParseWorkflowOutput(fields, `{"assessment":"ok","changes":[],"cleanedMemories":[{"version":1e400}]}`)
	if err == nil {
		t.Fatal("accepted a nested number outside the JSON value range")
	}
}

func TestWorkflowNumberChoicesPreserveNumericKind(t *testing.T) {
	var field Field
	if err := json.Unmarshal([]byte(`{"type":"number","required":true,"choices":[1.0]}`), &field); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(field)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"type":"number","required":true,"choices":[1.0]}` {
		t.Fatalf("field = %s", encoded)
	}
	fields := Fields{"value": field}
	if _, err := ParseWorkflowOutput(fields, `{"value":1e0}`); err != nil {
		t.Fatalf("equivalent float rejected: %v", err)
	}
	if _, err := ParseWorkflowOutput(fields, `{"value":1}`); err == nil {
		t.Fatal("integer matched float choice")
	}
}

func TestWorkflowNegativeZeroUsesFloatSemantics(t *testing.T) {
	integer := Fields{"value": {Kind: FieldInteger, Required: true}}
	if _, err := ParseWorkflowOutput(integer, `{"value":-0}`); err == nil {
		t.Fatal("accepted negative zero as integer")
	}
	number := Fields{"value": {Kind: FieldNumber, Required: true, Choices: []any{json.Number("0.0")}}}
	if _, err := ParseWorkflowOutput(number, `{"value":-0}`); err != nil {
		t.Fatalf("negative zero did not match float zero: %v", err)
	}
}
