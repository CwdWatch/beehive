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

func TestSnapshotChunkBudgetUsesCompactMessageSerialization(t *testing.T) {
	messages := []json.RawMessage{json.RawMessage(`{ "x" : 1 }`), json.RawMessage(`{ "y" : 2 }`)}
	chunks := chunkSnapshotMessages(messages, 16)
	if len(chunks) != 1 || len(chunks[0]) != 2 {
		t.Fatalf("chunks=%d", len(chunks))
	}
}

func TestElideSnapshotImagePayloadsKeepsToolResultMetadata(t *testing.T) {
	messages := []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"image","data":"keep","mimeType":"image/png"}]}`), json.RawMessage(`{"role":"toolResult","content":[{"type":"image","data":"abc","mimeType":"image/png"},{"type":"video","data":"xyz","mimeType":"video/mp4"}]}`)}
	ElideSnapshotImagePayloads(messages)
	var user, tool map[string]json.RawMessage
	_ = json.Unmarshal(messages[0], &user)
	_ = json.Unmarshal(messages[1], &tool)
	var userContent, toolContent []map[string]json.RawMessage
	_ = json.Unmarshal(user["content"], &userContent)
	_ = json.Unmarshal(tool["content"], &toolContent)
	if string(userContent[0]["data"]) != `"keep"` {
		t.Fatalf("user payload changed: %s", messages[0])
	}
	for i := range toolContent {
		var data string
		_ = json.Unmarshal(toolContent[i]["data"], &data)
		var size int
		_ = json.Unmarshal(toolContent[i]["elidedBytes"], &size)
		if data != "" || size != 3 {
			t.Fatalf("block=%s", toolContent[i])
		}
	}
	if string(toolContent[0]["mimeType"]) != `"image/png"` || string(toolContent[1]["mimeType"]) != `"video/mp4"` {
		t.Fatalf("mime metadata=%#v", toolContent)
	}
}

func TestStreamAttachSnapshotRejectsMissingSequenceAndCursor(t *testing.T) {
	for _, raw := range []string{
		`{"snapshot":{"messages":[]},"lastEventCursor":{"generation":"g1"}}`,
		`{"snapshot":{"messages":[]},"lastEventSequence":5,"lastEventCursor":{}}`,
		`{"snapshot":{"messages":[]},"lastEventSequence":null,"lastEventCursor":{"generation":"g1"}}`,
		`{"snapshot":{"messages":[]},"lastEventSequence":5,"lastEventCursor":{"generation":null}}`,
	} {
		if _, _, err := StreamAttachSnapshot(json.RawMessage(raw), "s1", SnapshotPurpose("attach")); err == nil {
			t.Fatalf("expected invalid snapshot metadata to fail: %s", raw)
		}
	}
}

func TestStreamAttachSnapshotFailsTransferForMalformedTranscript(t *testing.T) {
	raw := json.RawMessage(`{"snapshot":{"messages":"bad"},"lastEventSequence":5,"lastEventCursor":{"generation":"g1","sequence":5}}`)
	response, events, err := StreamAttachSnapshot(raw, "s1", SnapshotPurpose("attach"))
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(response, &result); err != nil {
		t.Fatal(err)
	}
	var snap map[string]json.RawMessage
	if err := json.Unmarshal(result["snapshot"], &snap); err != nil {
		t.Fatal(err)
	}
	if string(snap["messages"]) != `[]` {
		t.Fatalf("stream response retained transcript: %s", snap["messages"])
	}
	if len(events) != 1 {
		t.Fatalf("events=%d, want one failure record", len(events))
	}
	var failure map[string]json.RawMessage
	if err := json.Unmarshal(events[0], &failure); err != nil {
		t.Fatal(err)
	}
	if string(failure["type"]) != `"session_snapshot_failed"` || string(failure["error"]) != `"Session snapshot has a malformed messages payload: string"` {
		t.Fatalf("failure=%s", events[0])
	}
}
