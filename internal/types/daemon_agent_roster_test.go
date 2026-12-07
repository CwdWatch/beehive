package types

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRosterSummaryHelpersAndEntryRoundTrip(t *testing.T) {
	summary := json.RawMessage(`{"sessionId":"parent/path","runtimeKind":"subagent","rlmChildId":"child","parentSessionPath":"parent/path","streamingMessage":{},"sessionActions":[],"diagnostics":{},"keep":1}`)
	if got := RosterAgentIDForSummary(summary); got != "parent/path#child" {
		t.Fatalf("roster id=%q", got)
	}
	slim := SlimRosterSummary(summary)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(slim, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"streamingMessage", "sessionActions", "diagnostics"} {
		if _, ok := fields[key]; ok {
			t.Fatalf("slim summary retained %s", key)
		}
	}
	in := []byte(`{"agentId":"a","summary":{"sessionId":"s"},"status":"running","future":1}`)
	var entry AgentRosterEntry
	if err := json.Unmarshal(in, &entry); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal(in, &a)
	_ = json.Unmarshal(out, &b)
	aa, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	if !bytes.Equal(aa, bb) {
		t.Fatalf("entry roundtrip=%s", out)
	}
}

func TestSessionActivityTaskStateAndUnsignedUnread(t *testing.T) {
	options := SessionActivityOptions{IdleLabel: "idle"}
	for _, tc := range []struct{ input, want string }{{`{"taskState":"error"}`, "error"}, {`{"taskState":"completed"}`, "completed"}, {`{"backgroundWakesPausedUnread":4}`, "background wakes paused (4 unread)"}, {`{"backgroundWakesPausedUnread":-1}`, "idle"}, {`{"backgroundWakesPausedUnread":1.5}`, "idle"}} {
		if got := SessionActivityDetail(json.RawMessage(tc.input), options); got != tc.want {
			t.Errorf("input %s => %q, want %q", tc.input, got, tc.want)
		}
	}
}

// A Rust summary without a child ID falls back to the session ID.
func TestRosterAgentIDForSummaryNullChildID(t *testing.T) {
	summary := json.RawMessage(`{"sessionId":"s2","runtimeKind":"subagent","rlmChildId":null,"parentActiveSessionId":"a1"}`)
	if got := RosterAgentIDForSummary(summary); got != "s2" {
		t.Fatalf("roster id=%q, want s2", got)
	}
}
