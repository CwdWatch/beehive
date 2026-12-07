package core

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestReleaseDirectiveRequiresCanonicalToolName(t *testing.T) {
	for _, tc := range []struct {
		name string
		want []ReleaseEffect
	}{
		{types.PythonToolName, []ReleaseEffect{ReleaseEffectBody, ReleaseEffectKeep}},
		{"python", nil},
		{"ipython", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := agent.ToolResultMessage{ToolCallID: "prior", ToolName: "bash"}
			release := agent.ToolResultMessage{ToolCallID: "release", ToolName: tc.name, Details: map[string]any{"releaseToolOutputs": "last"}}
			messages := []agent.AgentMessage{{Role: "toolResult", ToolResult: &prior}, {Role: "toolResult", ToolResult: &release}}
			if got := LoopReleaseMask(messages); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("mask = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReleaseExchangeRejectsNullScalarsInProjection(t *testing.T) {
	for _, tc := range []struct {
		name, id, exchange string
		want               []ReleaseEffect
	}{
		{"null id", "", `[null,0,0]`, nil},
		{"null assistant timestamp", "a", `["a",null,0]`, nil},
		{"null result timestamp", "a", `["a",0,null]`, nil},
		{"valid", "a", `["a",0,0]`, []ReleaseEffect{ReleaseEffectOmit, ReleaseEffectKeep}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := agent.ToolResultMessage{ToolCallID: tc.id, ToolName: "bash", Timestamp: 0}
			release := agent.ToolResultMessage{ToolCallID: "release", ToolName: types.PythonToolName, Details: json.RawMessage(`{"releaseToolOutputs":{"exchanges":[` + tc.exchange + `]}}`)}
			messages := []agent.AgentMessage{{Role: "toolResult", ToolResult: &result}, {Role: "toolResult", ToolResult: &release}}
			if got := LoopReleaseMask(messages); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("mask = %v, want %v", got, tc.want)
			}
		})
	}
}
