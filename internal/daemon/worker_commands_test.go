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
func TestTranscriptPageReadsHistory(t *testing.T) {
	cases := []struct {
		name string
		page string
		want bool
	}{
		{name: "tail", page: `{"from":"end","limit":10}`, want: false},
		{name: "older end page", page: `{"from":"end","before":"entry-2","limit":10}`, want: true},
		{name: "start page", page: `{"from":"start","limit":10}`, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page := transcriptPage(json.RawMessage(`{"page":` + tc.page + `}`))
			if page == nil || page.ReadsHistory() != tc.want {
				t.Fatalf("page = %#v, ReadsHistory want %v", page, tc.want)
			}
		})
	}
}

func TestWorkflowContextCompactionWire(t *testing.T) {
	raw := workflowContextCompaction("summary", "repair")
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil || v["firstKeptEntryId"] != "" || v["customInstructions"] != "Context rewritten by workflow repair" {
		t.Fatalf("unexpected record: %s", raw)
	}
}
