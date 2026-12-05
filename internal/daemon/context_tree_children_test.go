package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestContextTreeChildBridgesMissingParent(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "sub-child")
	if err := os.MkdirAll(child, 0755); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"session","version":3,"id":"child","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}
{"type":"message","id":"a","parentId":null,"timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"original task"}}
{"type":"message","id":"b","parentId":"missing","timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant","content":[],"stopReason":"error"}}
`
	if err := os.WriteFile(filepath.Join(child, "session.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	node := LoadContextTreeChild(root, child, nil, ContextLedger{})
	if node == nil || node["label"] != "original task" || node["status"] != "error" {
		t.Fatalf("unexpected child: %#v", node)
	}
}
