package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
)

func TestSweepTranscriptConsumers(t *testing.T) {
	home := t.TempDir()
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	ts := core.OpenTranscripts(d)
	for _, id := range []string{"parent", "child"} {
		if err := ts.Create(context.Background(), id, `{}`); err != nil {
			t.Fatal(err)
		}
	}
	if err := ts.Append(context.Background(), "child", `{"type":"custom_message","customType":"agent_message","details":{"id":"spawn:c"}}`); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(home, "parent.jsonl")
	child := filepath.Join(home, "child.jsonl")
	ledger := NewRLMChildLedger(home, home)
	if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: "c", Parent: parent, Child: child, Depth: 1, Name: "child"}); err != nil {
		t.Fatal(err)
	}
	if !ledger.EdgeIsLive("c", child) {
		t.Fatal("database-backed edge not live")
	}
	if !sessionFileCarriesSpawnKickoff(home, &child, "spawn:c") {
		t.Fatal("database-backed kickoff not found")
	}
}
