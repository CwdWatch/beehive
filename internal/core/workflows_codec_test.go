package core

import (
	"encoding/json"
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
