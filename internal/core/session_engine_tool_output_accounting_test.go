package core

import (
	"reflect"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestToolOutputAccountingMixedImageAndText(t *testing.T) {
	accounting := NewToolOutputAccounting()
	result := agent.ToolResultMessage{
		ToolCallID: "mixed",
		ToolName:   "test",
		Content: []agent.ToolResultContent{
			{Type: "image", Image: &agent.ImageContent{}},
			agent.ToolResultText("abcde"),
		},
	}
	accounting.Landing(&result, nil, nil, agent.Model{})
	if got, want := accounting.Stats.Tokens, uint64(1202); got != want {
		t.Fatalf("mixed image and text tokens = %d, want %d", got, want)
	}
}

func TestToolOutputAccountingTracksReleaseReceipts(t *testing.T) {
	accounting := NewToolOutputAccounting()
	prefix := []agent.AgentMessage{}
	land := func(id, tool string, details any, chars int) {
		result := agent.ToolResultMessage{
			ToolCallID: id,
			ToolName:   tool,
			Content:    []agent.ToolResultContent{agent.ToolResultText(strings.Repeat("x", chars))},
			Details:    details,
			Timestamp:  int64(len(prefix) + 1),
		}
		accounting.Landing(&result, prefix, nil, agent.Model{})
		prefix = append(prefix, agent.AgentMessage{Role: "toolResult", ToolResult: &result})
	}
	read := func() ToolOutputStats {
		accounting.Stats.mu.RLock()
		defer accounting.Stats.mu.RUnlock()
		return ToolOutputStats{Tokens: accounting.Stats.Tokens, ResultsSinceRelease: accounting.Stats.ResultsSinceRelease, LastRelease: accounting.Stats.LastRelease}
	}

	land("first", "bash", nil, 40)
	if got, want := read(), (ToolOutputStats{Tokens: 10, ResultsSinceRelease: 1}); !reflect.DeepEqual(got, want) {
		t.Fatalf("initial accounting = %#v, want %#v", got, want)
	}
	land("current", types.PythonToolName, map[string]any{"releaseToolOutputs": "current"}, 400)
	current := "current"
	if got, want := read(), (ToolOutputStats{Tokens: 10, LastRelease: &current}); !reflect.DeepEqual(got, want) {
		t.Fatalf("current release accounting = %#v, want %#v", got, want)
	}
	land("all", types.PythonToolName, map[string]any{"releaseToolOutputs": "all"}, 0)
	all := "all"
	if got, want := read(), (ToolOutputStats{LastRelease: &all}); !reflect.DeepEqual(got, want) {
		t.Fatalf("all release accounting = %#v, want %#v", got, want)
	}
}
