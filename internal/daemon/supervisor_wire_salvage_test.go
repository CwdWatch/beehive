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
	if len(lines) != 1 || json.Unmarshal(lines[0], &failure) != nil || failure["type"] != "response" || failure["success"] != false || failure["error"] != "stream failed" {
		t.Fatalf("failure lines: %q", lines)
	}
}

func TestSupervisorStreamedAttachLinesStreamsSnapshotChunks(t *testing.T) {
	id := "request-1"
	response := StreamedAttachResponse{
		Type:    "response",
		ID:      &id,
		Command: "attach",
		Success: true,
		Data:    json.RawMessage(`{"snapshot":{"messages":[{"role":"user","content":"hello"}]},"lastEventSequence":7,"lastEventCursor":{"generation":"gen-1"}}`),
	}
	lines, emitted := (&Supervisor{}).streamedAttachLines(response, "root", SnapshotPurpose("session"))
	if emitted || len(lines) != 4 {
		t.Fatalf("streamed lines = %q, emitted = %t", lines, emitted)
	}
	var head struct {
		Type string `json:"type"`
		Data struct {
			SnapshotStream SnapshotStream `json:"snapshotStream"`
			Snapshot       struct {
				Messages []json.RawMessage `json:"messages"`
			} `json:"snapshot"`
		} `json:"data"`
	}
	if err := json.Unmarshal(lines[0], &head); err != nil {
		t.Fatal(err)
	}
	if head.Type != "response" || head.Data.SnapshotStream.ID != "root-gen-1-7" || head.Data.SnapshotStream.MessageCount != 1 || len(head.Data.Snapshot.Messages) != 0 {
		t.Fatalf("streamed attach head = %+v", head)
	}
	expected := []string{"session_snapshot_begin", "session_snapshot_chunk", "session_snapshot_end"}
	for i, want := range expected {
		var event struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(lines[i+1], &event); err != nil {
			t.Fatal(err)
		}
		if event.Type != want {
			t.Fatalf("event %d type = %q, want %q", i, event.Type, want)
		}
	}
}
