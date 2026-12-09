package daemon

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestCreateTargetKeepsMissingSessionPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.jsonl")
	payload, err := json.Marshal(map[string]any{"sessionPath": path})
	if err != nil {
		t.Fatal(err)
	}
	target, err := CreateTarget(DaemonCommand{Type: "create", Payload: payload})
	if err != nil || target != path {
		t.Fatalf("target = %q, err = %v; want %q", target, err, path)
	}
}
