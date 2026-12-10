package daemon

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestAttachReplayNonemptyWireOrder(t *testing.T) {
	store := &SessionFile{Header: SessionHeader{ID: "session"}}
	id := "first"
	store.appendIndexedEntry(SessionStoreEntry{Type: "message", ID: id, Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"hello"}`)}})
	store.appendIndexedEntry(SessionStoreEntry{Type: "message", ID: "second", ParentID: &id, Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"assistant","content":"reply"}`)}})
	store.LeafID = "second"
	store.publishStoreState()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = store
		core.Generation = "generation"
		core.LastEventSequence = 9
	})
	response := w.HandleAttach(json.RawMessage(`{"clientId":"client","capabilities":[],"resumeCursor":{"generation":"generation","sequence":4}}`))
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(encoded))
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	var keys []string
	values := map[string]json.RawMessage{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		key := token.(string)
		keys = append(keys, key)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			t.Fatal(err)
		}
		values[key] = value
	}
	want := []string{"protocol", "activeSessionId", "state", "messages", "snapshot", "replay", "lastEventSequence", "lastEventCursor", "client"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
	dec = json.NewDecoder(bytes.NewReader(values["snapshot"]))
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	keys = nil
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, token.(string))
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			t.Fatal(err)
		}
	}
	want = []string{"activeSessionId", "summary", "state", "messages", "lastEventSequence", "lastEventCursor", "children"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("snapshot keys = %v, want %v", keys, want)
	}
	if string(values["messages"]) != `[{"role":"user","content":"hello"},{"role":"assistant","content":"reply"}]` {
		t.Errorf("messages = %s", values["messages"])
	}
	if string(values["replay"]) != `{"status":"unavailable","fromSequence":4,"toSequence":9,"fromCursor":{"generation":"generation","sequence":4},"toCursor":{"generation":"generation","sequence":9},"reason":"event_replay_not_available"}` {
		t.Errorf("replay = %s", values["replay"])
	}
	if string(values["lastEventCursor"]) != `{"generation":"generation","sequence":9}` {
		t.Errorf("cursor = %s", values["lastEventCursor"])
	}
}
