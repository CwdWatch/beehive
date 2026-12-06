package daemon

import (
	"encoding/json"
	"testing"
)

// These catalog rows exercise the session_info projection in Rust ACP sessions.rs.
func TestAcpListSavedMetadataFixture(t *testing.T) {
	const fixture = `{"sessions":[
      {"id":"named","cwd":"/work","name":"Project","firstMessage":"hello","modified":"2026-01-02T03:04:05Z","rlmDepth":0,"messageCount":2},
      {"id":"unnamed","cwd":"/work","name":null,"firstMessage":"first prompt","modified":"","rlmDepth":0,"messageCount":1},
      {"id":"child","cwd":"/work","name":"Child","rlmDepth":1,"messageCount":2},
      {"id":"empty","cwd":"/work","rlmDepth":0,"messageCount":0},
      {"id":"other","cwd":"/other","firstMessage":"other prompt","rlmDepth":0,"messageCount":1}
    ],"nextCursor":"next"}`
	var page map[string]any
	if err := json.Unmarshal([]byte(fixture), &page); err != nil {
		t.Fatal(err)
	}
	sink := make(AcpFrameSink, 1)
	AcpHandleSessionList(7, map[string]any{"cwd": "/work"}, &AcpDaemonState{}, listTestBackend{page}, sink)
	got, err := json.Marshal(<-sink)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"id":7,"jsonrpc":"2.0","result":{"nextCursor":"next","sessions":[{"cwd":"/work","sessionId":"named","title":"Project","updatedAt":"2026-01-02T03:04:05Z"},{"cwd":"/work","sessionId":"unnamed","title":"first prompt"}]}}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
