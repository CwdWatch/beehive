package daemon

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestSalvageCommandIDAndTypeForEnvelopeAndBareCommand(t *testing.T) {
	id := SalvageID(`{"id":"req-7","command":{"type":"attach"}}`)
	if id == nil || *id != "req-7" {
		t.Fatalf("id: %v", id)
	}
	typ := SalvageCommandType(`{"id":"req-7","command":{"type":"attach"}}`)
	if typ == nil || *typ != "attach" {
		t.Fatalf("type: %v", typ)
	}
	typ = SalvageCommandType(`{"type":"ping"}`)
	if typ == nil || *typ != "ping" {
		t.Fatalf("bare type: %v", typ)
	}
	if SalvageID(`not-json`) != nil || SalvageCommandType(`[]`) != nil {
		t.Fatal("invalid lines must not salvage fields")
	}
}

func TestStreamedAttachLinesPreserveResponseThenEventsAndFailBeforeSnapshot(t *testing.T) {
	response := StreamedAttachResponse{Command: "attach", Success: true, Data: []byte(`{"snapshot":1}`)}
	lines, emitted := StreamedAttachLines(response, "root", SnapshotPurpose("session"), func(data json.RawMessage, id string, purpose SnapshotPurpose) (json.RawMessage, []json.RawMessage, error) {
		if id != "root" || purpose != "session" {
			t.Fatalf("stream args: %s %s", id, purpose)
		}
		return []byte(`{"streamed":true}`), []json.RawMessage{json.RawMessage(`{"type":"event"}`)}, nil
	})
	if emitted || len(lines) != 2 {
		t.Fatalf("lines=%q emitted=%v", lines, emitted)
	}
	var first map[string]any
	if err := json.Unmarshal(lines[0], &first); err != nil {
		t.Fatal(err)
	}
	if first["type"] != "response" || first["data"].(map[string]any)["streamed"] != true {
		t.Fatalf("response line: %s", lines[0])
	}
	if string(lines[1]) != `{"type":"event"}` {
		t.Fatalf("event line: %s", lines[1])
	}
	lines, _ = StreamedAttachLines(response, "root", SnapshotPurpose("session"), func(json.RawMessage, string, SnapshotPurpose) (json.RawMessage, []json.RawMessage, error) {
		return nil, nil, errors.New("stream failed")
	})
	var failure map[string]any
	if len(lines) != 1 || json.Unmarshal(lines[0], &failure) != nil || failure["success"] != false || failure["error"] != "stream failed" {
		t.Fatalf("failure lines: %q", lines)
	}
}
