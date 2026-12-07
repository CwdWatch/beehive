package core

import (
	"encoding/json"
	"os"
	"path/filepath"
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
