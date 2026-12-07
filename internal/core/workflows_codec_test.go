package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestWorkflowSubagentsAllowedModelsSerialization(t *testing.T) {
	for _, tc := range []struct {
		name   string
		models []string
		want   string
	}{
		{"absent", nil, `{}`},
		{"explicitly empty", []string{}, `{"allowedModels":[]}`},
		{"configured", []string{"provider/model"}, `{"allowedModels":["provider/model"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(WorkflowSubagents{AllowedModels: tc.models})
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestReadWorkflowRejectsTrailingJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.json")
	definition := `{"version":1,"model":"test/local","prompt":"Check","inputFields":{},"outputFields":{}}`
	for _, tc := range []struct {
		name    string
		suffix  string
		wantErr bool
	}{
		{"whitespace", " \n\t", false},
		{"second value", " {}", true},
		{"garbage", " garbage", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(definition+tc.suffix), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := readWorkflowDir(dir, "test.json")
			if (err != nil) != tc.wantErr {
				t.Fatalf("readWorkflowDir error = %v, want error = %v", err, tc.wantErr)
			}
		})
	}
}

func TestReadWorkflowRequiresFields(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name       string
		definition string
	}{
		{"missing inputFields", `{"version":1,"model":"test/local","prompt":"Check","outputFields":{}}`},
		{"null inputFields", `{"version":1,"model":"test/local","prompt":"Check","inputFields":null,"outputFields":{}}`},
		{"missing outputFields", `{"version":1,"model":"test/local","prompt":"Check","inputFields":{}}`},
		{"null outputFields", `{"version":1,"model":"test/local","prompt":"Check","inputFields":{},"outputFields":null}`},
		{"missing context flag", `{"version":1,"model":"test/local","prompt":"Check","inputFields":{},"outputFields":{},"context":{}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "test.json"), []byte(tc.definition), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := readWorkflowDir(dir, "test.json"); err == nil {
				t.Fatal("expected missing or null required field to be rejected")
			}
		})
	}
}

func TestWorkflowPublicLoadOptionalNullAndDefaults(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".beehive", "workflows")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	definition := `{"version":1,"model":"test/local","prompt":"Check","subagents":{"allowedModels":null},"inputFields":{"n":{"type":"number","required":false,"choices":[1,1.0]},"s":{"type":"string","required":false,"description":null,"choices":null}},"outputFields":{}}`
	if err := os.WriteFile(filepath.Join(dir, "valid.json"), []byte(definition), 0600); err != nil {
		t.Fatal(err)
	}
	invalid := strings.Replace(definition, `"version":1`, `"version":1,"overrideSubagentModels":null`, 1)
	if err := os.WriteFile(filepath.Join(dir, "invalid.json"), []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	names, err := ListWorkflows(root, filepath.Join(root, "agent"))
	if err != nil || !slices.Contains(names, "invalid") || !slices.Contains(names, "valid") {
		t.Fatalf("list = %v, error %v", names, err)
	}
	if _, err := LoadWorkflow(root, filepath.Join(root, "agent"), "invalid"); err == nil {
		t.Fatal("null overrideSubagentModels must be rejected")
	}
	workflow, err := LoadWorkflow(root, filepath.Join(root, "agent"), "valid")
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(workflow)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"model":"test/local","subagents":{},"prompt":"Check","inputFields":{"n":{"type":"number","required":false,"choices":[1,1.0]},"s":{"type":"string","required":false}},"outputFields":{}}`
	if string(got) != want {
		t.Fatalf("serialized definition = %s, want %s", got, want)
	}
}

func TestWorkflowLoadNumericChoiceUniqueness(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".beehive", "workflows")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, choices string
		wantErr       bool
	}{
		{"equivalent-floats", `1.0,1e0`, true},
		{"integer-and-float", `1,1.0`, false},
		{"nested-equivalent-floats", `{"n":1.0},{"n":1e0}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind := "number"
			if strings.HasPrefix(tc.choices, "{") {
				kind = "object"
			}
			definition := `{"version":1,"model":"test/local","prompt":"Check","inputFields":{"n":{"type":"` + kind + `","required":false,"choices":[` + tc.choices + `]}},"outputFields":{}}`
			if err := os.WriteFile(filepath.Join(dir, "numeric.json"), []byte(definition), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadWorkflow(root, filepath.Join(root, "agent"), "numeric")
			if (err != nil) != tc.wantErr {
				t.Fatalf("LoadWorkflow error = %v, want error = %v", err, tc.wantErr)
			}
		})
	}
}

func TestWorkflowLegacyFieldWithoutChoicesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	definition := `{"version":1,"model":"test/local","prompt":"Check","inputFields":{"item":{"type":"string","required":true}},"outputFields":{}}`
	if err := os.WriteFile(filepath.Join(dir, "source.json"), []byte(definition), 0600); err != nil {
		t.Fatal(err)
	}
	workflow, err := readWorkflowDir(dir, "source.json")
	if err != nil {
		t.Fatal(err)
	}
	workflow.Prompt = "Edited"
	if err := CreateWorkflow(dir, "copy", *workflow); err != nil {
		t.Fatal(err)
	}
	copy, err := readWorkflowDir(filepath.Join(dir, ".beehive", "workflows"), "copy.json")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(copy, workflow) {
		t.Fatalf("round trip = %#v, want %#v", copy, workflow)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".beehive", "workflows", "copy.json"))
	if err != nil {
		t.Fatal(err)
	}
	var written struct {
		InputFields map[string]map[string]json.RawMessage `json:"inputFields"`
	}
	if err := json.Unmarshal(data, &written); err != nil {
		t.Fatal(err)
	}
	if _, ok := written.InputFields["item"]["choices"]; ok {
		t.Fatal("absent choices must stay absent when written")
	}
}

func TestWorkflowDefinitionPreservesLargeChoiceNumbers(t *testing.T) {
	dir := t.TempDir()
	definition := `{"version":1,"model":"test/local","prompt":"Check","inputFields":{"n":{"type":"integer","required":true,"choices":[9007199254740992,9007199254740993]},"nested":{"type":"object","required":false,"choices":[{"n":9007199254740993}]}},"outputFields":{}}`
	if err := os.WriteFile(filepath.Join(dir, "source.json"), []byte(definition), 0600); err != nil {
		t.Fatal(err)
	}
	workflow, err := readWorkflowDir(dir, "source.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateWorkflow(dir, "copy", *workflow); err != nil {
		t.Fatal(err)
	}
	copy, err := readWorkflowDir(filepath.Join(dir, ".beehive", "workflows"), "copy.json")
	if err != nil {
		t.Fatal(err)
	}
	want := []any{json.Number("9007199254740992"), json.Number("9007199254740993")}
	if !reflect.DeepEqual(copy.InputFields["n"].Choices, want) {
		t.Fatalf("integer choices = %#v, want %#v", copy.InputFields["n"].Choices, want)
	}
	nested := []any{map[string]any{"n": json.Number("9007199254740993")}}
	if !reflect.DeepEqual(copy.InputFields["nested"].Choices, nested) {
		t.Fatalf("nested choices = %#v, want %#v", copy.InputFields["nested"].Choices, nested)
	}
}
