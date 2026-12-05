package daemon

import (
	"encoding/json"
	"testing"
)

func TestStreamAttachSnapshotChunksAndStripsTranscript(t *testing.T) {
	raw := json.RawMessage(`{"snapshot":{"messages":[{"role":"user","content":"a"}],"summary":{}},"lastEventSequence":5,"lastEventCursor":{"generation":"g1","sequence":5}}`)
	response, events, err := StreamAttachSnapshot(raw, "s1", SnapshotPurpose("attach"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(response, &got); err != nil {
		t.Fatal(err)
	}
	var stream SnapshotStream
	if err = json.Unmarshal(got["snapshotStream"], &stream); err != nil {
		t.Fatal(err)
	}
	if stream.ID != "s1-g1-5" || stream.MessageCount != 1 {
		t.Fatalf("stream=%+v", stream)
	}
	if len(events) != 3 {
		t.Fatalf("events=%d", len(events))
	}
	var begin, chunk map[string]json.RawMessage
	_ = json.Unmarshal(events[0], &begin)
	_ = json.Unmarshal(events[1], &chunk)
	if string(begin["type"]) != `"session_snapshot_begin"` || string(chunk["type"]) != `"session_snapshot_chunk"` {
		t.Fatalf("events=%s %s", events[0], events[1])
	}
}
func TestSnapshotChunkBudgetKeepsOversizedMessagesWhole(t *testing.T) {
	msgs := []json.RawMessage{json.RawMessage(`{"x":"` + string(make([]byte, SnapshotTargetChunkBytes)) + `"}`), json.RawMessage(`{"y":1}`)}
	chunks := chunkSnapshotMessages(msgs, SnapshotTargetChunkBytes)
	if len(chunks) != 2 || len(chunks[0]) != 1 || string(chunks[1][0]) != string(msgs[1]) {
		t.Fatalf("chunks=%d", len(chunks))
	}
}
