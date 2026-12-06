package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func recentAnchorEntry(t *testing.T, role string, content json.RawMessage) FileEntry {
	t.Helper()
	entry, err := makeSessionFileEntry("message", entryBase{}, map[string]any{
		"message": AgentMessage{Role: role, Content: content},
	})
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestExtractRecentStateAnchorSelectsNewestKeptAssistantText(t *testing.T) {
	assistant := func(texts ...string) json.RawMessage {
		blocks := make([]agent.AssistantContent, 0, len(texts))
		for _, text := range texts {
			blocks = append(blocks, agent.AssistantContent{Type: "text", Text: &agent.TextContent{Text: text}})
		}
		raw, err := json.Marshal(blocks)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	entries := []FileEntry{
		recentAnchorEntry(t, "assistant", assistant("outside")),
		recentAnchorEntry(t, "user", json.RawMessage(`"prompt"`)),
		recentAnchorEntry(t, "assistant", assistant(" \t ")),
		recentAnchorEntry(t, "assistant", assistant(" newest ", "", "state ")),
		recentAnchorEntry(t, "assistant", assistant("after range")),
	}

	got := ExtractRecentStateAnchor(entries, 1, 4)
	if got == nil || *got != "newest \n\nstate" {
		t.Fatalf("ExtractRecentStateAnchor() = %v, want newest kept assistant text", got)
	}
}

func TestExtractRecentStateAnchorTruncatesByUnicodeCharactersFromTail(t *testing.T) {
	text := strings.Repeat("é", 1999) + "🔥a"
	content, err := json.Marshal([]agent.AssistantContent{{
		Type: "text",
		Text: &agent.TextContent{Text: text},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := ExtractRecentStateAnchor([]FileEntry{recentAnchorEntry(t, "assistant", content)}, 0, 1)
	want := strings.Repeat("é", 1998) + "🔥a"
	if got == nil {
		t.Fatal("ExtractRecentStateAnchor() returned nil")
	}
	if *got != want {
		t.Fatalf("ExtractRecentStateAnchor() returned %d chars, want %d", len([]rune(*got)), len([]rune(want)))
	}
}
