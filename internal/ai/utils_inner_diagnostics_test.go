package ai

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestCreateAssistantMessageDiagnosticPreservesDetailsOrderAndValues(t *testing.T) {
	details := json.RawMessage(`{"z":9007199254740993,"a":{"second":2,"first":1},"m":[true,null]}`)
	got := CreateAssistantMessageDiagnostic("failure", nil, details).Details
	if !reflect.DeepEqual(got.Keys, []string{"z", "a", "m"}) {
		t.Fatalf("keys = %v, want input order", got.Keys)
	}
	for key, want := range map[string]string{"z": `9007199254740993`, "a": `{"second":2,"first":1}`, "m": `[true,null]`} {
		if string(got.Values[key]) != want {
			t.Errorf("details[%q] = %s, want %s", key, got.Values[key], want)
		}
	}
}
