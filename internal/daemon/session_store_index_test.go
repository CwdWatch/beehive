package daemon

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestIndexedAttributionVisibleBeforeReopen(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Path = filepath.Join(t.TempDir(), "session.jsonl")
	target, err := store.PersistEntry("message", map[string]json.RawMessage{
		"message": json.RawMessage(`{"role":"assist\u0061nt","content":[],"usage":{"input":1}}`),
	}, "2026-01-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	for _, aggregate := range []string{` {"input":2}`, ` {"input":3}`} {
		_, err = store.PersistEntry("child_usage_attributed", map[string]json.RawMessage{
			"targetId":       json.RawMessage(`"` + target + `"`),
			"aggregateUsage": json.RawMessage(aggregate),
		}, "2026-01-01T00:00:00Z")
		if err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := OpenSessionFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	live, liveNeedsPrefix := store.SessionMessagesWindowed(0, 1, nil, nil)
	loaded, loadedNeedsPrefix := reopened.SessionMessagesWindowed(0, 1, nil, nil)
	if liveNeedsPrefix || loadedNeedsPrefix || len(live.Rows) != 1 || len(loaded.Rows) != 1 {
		t.Fatalf("unexpected windows: live=%+v reopened=%+v", live, loaded)
	}
	var liveMessage, loadedMessage map[string]json.RawMessage
	if err := json.Unmarshal(live.Rows[0].Message, &liveMessage); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(loaded.Rows[0].Message, &loadedMessage); err != nil {
		t.Fatal(err)
	}
	if string(liveMessage["usage"]) != string(loadedMessage["usage"]) || string(liveMessage["usage"]) != `{"input":3}` {
		t.Fatalf("live usage %s, reopened usage %s", liveMessage["usage"], loadedMessage["usage"])
	}
}
