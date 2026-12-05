package daemon

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRPCSessionHandleLeaseBlocksReplacement(t *testing.T) {
	session := NewRPCSession(nil, nil, nil)
	_, release := session.HandleLease()
	if session.mu.TryLock() {
		session.mu.Unlock()
		t.Fatal("replacement lock acquired while a handle lease was held")
	}
	release()
	if !session.mu.TryLock() {
		t.Fatal("replacement lock remained blocked after releasing the handle lease")
	}
	session.mu.Unlock()
}

func TestRPCSessionBuffersConnectionEventsUntilPromptResponseFlush(t *testing.T) {
	var output bytes.Buffer
	writer := NewLineWriter(&output)
	defer writer.Close()
	session := NewRPCSession(nil, nil, writer)

	session.SetPromptResponsePending(true)
	session.WriteConnectionOutput(map[string]any{"sequence": 1})
	session.WriteConnectionOutput(map[string]any{"sequence": 2})
	writer.Drain()
	if output.Len() != 0 {
		t.Fatalf("buffered events reached the writer before the prompt response flush: %q", output.String())
	}

	session.FlushConnectionEvents()
	writer.Drain()
	writer.Close()

	lines := bytes.Split(bytes.TrimSpace(output.Bytes()), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("got %d flushed frames, want 2: %q", len(lines), output.String())
	}
	var first, second map[string]any
	if err := json.Unmarshal(lines[0], &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(lines[1], &second); err != nil {
		t.Fatal(err)
	}
	if first["sequence"] != float64(1) || second["sequence"] != float64(2) {
		t.Fatalf("flush changed event order: %v then %v", first, second)
	}
}
