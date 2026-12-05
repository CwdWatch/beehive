package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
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

func TestRPCSessionReleasesLeasesWhenHandlesRetire(t *testing.T) {
	root := t.TempDir()
	oldPath := filepath.Join(root, "old.jsonl")
	nextPath := filepath.Join(root, "next.jsonl")
	oldLease, err := AcquireRuntimeSessionLease(oldPath, root)
	if err != nil {
		t.Fatal(err)
	}
	defer oldLease.Release()
	nextLease, err := AcquireRuntimeSessionLease(nextPath, root)
	if err != nil {
		t.Fatal(err)
	}
	defer nextLease.Release()

	oldHandle := &RPCEngineHandle{SessionLease: oldLease}
	releaseRPCEngineSessionLease(oldHandle)
	if LiveLeaseOwnerFor(root, oldPath) != nil {
		t.Fatal("replaced handle retained its session lease")
	}
	if LiveLeaseOwnerFor(root, nextPath) == nil {
		t.Fatal("replacement handle lost its session lease")
	}

	session := NewRPCSession(&RPCEngineHandle{SessionLease: nextLease}, nil, nil)
	if err := session.Dispose(context.Background()); err != nil {
		t.Fatal(err)
	}
	if LiveLeaseOwnerFor(root, nextPath) != nil {
		t.Fatal("disposed handle retained its session lease")
	}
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
