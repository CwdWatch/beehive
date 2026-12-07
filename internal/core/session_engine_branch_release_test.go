package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestBranchSummaryRequestOmitsReleasedBodiesWithoutReplayingDirectives(t *testing.T) {
	var entries []types.FileEntry
	for i, item := range []struct{ text, release string }{
		{"obsolete checkpoint", "all"}, {"first finding", "last"},
		{"raw evidence", ""}, {"second finding", "last"}, {"unreleased bulk", ""},
	} {
		details := "null"
		if item.release != "" {
			details = fmt.Sprintf(`{"releaseToolOutputs":%q}`, item.release)
		}
		raw := fmt.Sprintf(`{"type":"message","id":"%d","parentId":null,"timestamp":"2026-01-01T00:00:00Z","message":{"role":"toolResult","toolCallId":"%d","toolName":"python_repl","content":[{"type":"text","text":%q}],"isError":false,"timestamp":0,"details":%s}}`, i, i, item.text, details)
		var entry types.FileEntry
		if err := json.Unmarshal([]byte(raw), &entry); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry)
	}
	request, _ := BuildBranchSummaryRequest(entries, 0, nil, false)
	if len(request) != 1 {
		t.Fatalf("request count = %d", len(request))
	}
	var user struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(request[0].Raw, &user); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"first finding", "second finding", "unreleased bulk"} {
		if !strings.Contains(user.Content, text) {
			t.Errorf("request missing %q: %s", text, user.Content)
		}
	}
	if strings.Contains(user.Content, "[tool output released]") {
		t.Errorf("request retained released-body placeholder: %s", user.Content)
	}
	for _, text := range []string{"obsolete checkpoint", "raw evidence"} {
		if strings.Contains(user.Content, text) {
			t.Errorf("request contains released body %q: %s", text, user.Content)
		}
	}
}
