package daemon

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestRebindConnectionPublishesDurableSessionIdentity(t *testing.T) {
	sessionID := "durable-session"
	resident := NewResidentWorker("current-active", WorkerDescriptor{
		RootActiveSessionID: "current-active", RootSessionID: &sessionID, SessionFile: "/session.jsonl",
	}, "")
	subscribers := NewSessionSubscribers()
	attached := NewClientSubscriptions("client", 1)
	attached.Attach(subscribers, "old-active")
	supervisor := &Supervisor{subscribers: subscribers}
	if got := supervisor.RebindConnection("old-active", resident, attached); got != "current-active" {
		t.Fatalf("rebound to %q", got)
	}
	select {
	case raw := <-attached.Queue:
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"type": "session_binding", "previousActiveSessionId": "old-active", "activeSessionId": "current-active", "sessionId": "durable-session", "sessionFile": "/session.jsonl"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("binding = %#v, want %#v", got, want)
		}
	default:
		t.Fatal("missing session binding")
	}
}
