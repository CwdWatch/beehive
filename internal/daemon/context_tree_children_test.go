package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestContextTreeChildBridgesMissingParent(t *testing.T) {
	home := t.TempDir()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.Create(ctx, "child", `{"type":"session","version":3,"id":"child","timestamp":"2026-01-01T00:00:00Z","cwd":"/","parentSession":"parent"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, "child", `{"type":"message","id":"a","parentId":null,"timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"original task"}}`, `{"type":"message","id":"b","parentId":"missing","timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant","content":[],"stopReason":"error"}}`); err != nil {
		t.Fatal(err)
	}
	_, node := loadContextTreeChildWithPath(filepath.Join(home, "session-artifacts"), "child", "sub-child", nil, ContextLedger{})
	if node == nil || node["label"] != "original task" || node["status"] != "error" {
		t.Fatalf("unexpected child: %#v", node)
	}
	children := LoadContextTreeChildren(filepath.Join(home, "session-artifacts"), "parent", nil, nil, ContextLedger{})
	if len(children) != 1 {
		t.Fatalf("children = %#v", children)
	}
}

func TestContextTreeTombstoneKeepsIdentityWithoutLoadingChild(t *testing.T) {
	home := t.TempDir()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), "child", `{"type":"session","id":"child","timestamp":"t","cwd":"/","parentSession":"parent"}`); err != nil {
		t.Fatal(err)
	}
	ledger := ContextLedger{TombstonedFiles: map[string]struct{}{"child": {}}}
	path, node := loadContextTreeChildWithPath(SessionArtifactsDir(home), "child", "sub-child", nil, ledger)
	if path != "child" || node != nil {
		t.Fatalf("tombstoned child: path=%q node=%#v", path, node)
	}
}
