package daemon

import (
	"encoding/json"
	"testing"
)

func TestChildNamesParentUsesFlattenedRuntimeMetadata(t *testing.T) {
	command := json.RawMessage(`{"sessionPath":"/tmp/child.jsonl","runtimeMetadata":{"kind":"subagent","parentActiveSessionId":"p-1","rlmDepth":1}}`)
	if !ChildNamesParent(command, "p-1") {
		t.Fatal("expected matching child")
	}
	if ChildNamesParent(command, "p-2") {
		t.Fatal("different parent must not match")
	}
	if ChildNamesParent(json.RawMessage(`{"sessionPath":"/tmp/root.jsonl"}`), "p-1") {
		t.Fatal("top-level create must not match")
	}
}
