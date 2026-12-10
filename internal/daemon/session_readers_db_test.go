package daemon

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSessionStreamAndUsageReadDatabase(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.Create(ctx, "saved", `{"type":"session","version":3,"id":"saved","timestamp":"t","cwd":"/work"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, "saved", `{"type":"message","id":"u","timestamp":"t","message":{"role":"user","content":"hello"}}`, `{"type":"message","id":"a","parentId":"u","timestamp":"t","message":{"role":"assistant","usage":{"input":11,"output":3}}}`); err != nil {
		t.Fatal(err)
	}
	rows, err := StreamUserMessages("/old/123_saved.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]string
	if len(rows) != 1 || json.Unmarshal(rows[0], &row) != nil || row["text"] != "hello" {
		t.Fatalf("rows = %s", rows)
	}
	scan, err := scanFile("saved")
	if err != nil {
		t.Fatal(err)
	}
	if scan.RetainedEntries() != 1 {
		t.Fatalf("usage = %#v", scan)
	}
}
