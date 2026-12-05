package core

import (
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestBuildSummarizationRequestIncludesPriorSummaryAndAnchor(t *testing.T) {
	previous := "known state"
	anchor := "newest retained action"
	request := BuildSummarizationRequest([]AgentMessage{{Role: "user", User: &agent.UserMessage{Content: "older conversation"}}}, nil, &previous, &anchor)
	if len(request) != 1 || request[0].User == nil {
		t.Fatalf("request = %#v", request)
	}
	for _, want := range []string{"older conversation", "<previous-summary>\nknown state", "<recent-state-anchor>", "newest retained action", "## Goal"} {
		if !strings.Contains(request[0].User.Content, want) {
			t.Errorf("request missing %q", want)
		}
	}
}

func TestTurnPrefixAndSplitSummaryFormats(t *testing.T) {
	request := BuildTurnPrefixRequest([]AgentMessage{{Role: "user", User: &agent.UserMessage{Content: "turn prefix"}}})
	if len(request) != 1 || !strings.Contains(request[0].User.Content, "## Original Request") {
		t.Fatalf("turn-prefix request = %#v", request)
	}
	if got := SplitSummary("history", "turn"); got != "history\n\n---\n\n**Turn Context (split turn):**\n\nturn" {
		t.Fatalf("split = %q", got)
	}
}

func TestFileOpsBlockUsesCompactionTags(t *testing.T) {
	if got, want := FileOpsBlock([]string{"a.go"}, []string{"b.go"}), "\n\n<read-files>\na.go\n</read-files>\n\n<modified-files>\nb.go\n</modified-files>"; got != want {
		t.Fatalf("block = %q, want %q", got, want)
	}
}
