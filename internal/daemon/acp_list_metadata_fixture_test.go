package daemon

import (
	"encoding/json"
	"errors"
	"testing"
)

// These catalog rows exercise the session_info projection in Rust ACP sessions.rs.
func TestAcpListSavedMetadataFixture(t *testing.T) {
	const fixture = `{"sessions":[
      {"id":"named","cwd":"/work","name":"Project","firstMessage":"hello","modified":"2026-01-02T03:04:05Z","rlmDepth":0,"messageCount":2},
      {"id":"unnamed","cwd":"/work","name":null,"firstMessage":"first prompt","modified":"","rlmDepth":0,"messageCount":1},
      {"id":"invalid-depth","cwd":"/work","rlmDepth":-1,"messageCount":1},
      {"id":"invalid-count","cwd":"/work","rlmDepth":0,"messageCount":-1},
      {"id":"fractional-depth","cwd":"/work","rlmDepth":0.5,"messageCount":1},
      {"id":"fractional-count","cwd":"/work","messageCount":1.5},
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
	const want = `{"id":7,"jsonrpc":"2.0","result":{"sessions":[{"sessionId":"named","cwd":"/work","title":"Project","updatedAt":"2026-01-02T03:04:05Z"},{"sessionId":"unnamed","cwd":"/work","title":"first prompt"},{"sessionId":"invalid-depth","cwd":"/work"},{"sessionId":"fractional-depth","cwd":"/work"}],"nextCursor":"next"}}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

type failingListBackend struct{ listTestBackend }

func (failingListBackend) ListSavedSessions(_ string, _ uint64, _ *string) (map[string]any, error) {
	return nil, errors.New("catalog unavailable")
}

func TestAcpListErrorMetadataFixture(t *testing.T) {
	sink := make(AcpFrameSink, 1)
	AcpHandleSessionList("req", nil, &AcpDaemonState{}, failingListBackend{}, sink)
	got, err := json.Marshal(<-sink)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"error":{"code":-32603,"data":{"details":"catalog unavailable"},"message":"Internal error"},"id":"req","jsonrpc":"2.0"}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
