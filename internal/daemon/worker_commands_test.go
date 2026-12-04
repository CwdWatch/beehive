package daemon

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClearedAgentMessageBounceHonorsRuneLimit(t *testing.T) {
	got := clearedAgentMessageBounceText(strings.Repeat("界", 20000), strings.Repeat("文", 20000))
	if utf8.RuneCountInString(got) != defaultAgentMessageMaxChars || !strings.HasPrefix(got, "Your agent message was cleared from ") {
		t.Fatalf("invalid bounded notice (%d runes)", utf8.RuneCountInString(got))
	}
}
func TestWorkflowContextCompactionWire(t *testing.T) {
	raw := workflowContextCompaction("summary", "repair")
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil || v["firstKeptEntryId"] != "" || v["customInstructions"] != "Context rewritten by workflow repair" {
		t.Fatalf("unexpected record: %s", raw)
	}
}
