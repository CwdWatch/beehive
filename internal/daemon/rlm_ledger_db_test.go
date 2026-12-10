package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestLedgerDatabaseConcurrentSpawn(t *testing.T) {
	home := t.TempDir()
	a := NewRLMChildLedger(home, filepath.Join(home, "sessions"))
	b := NewRLMChildLedger(home, filepath.Join(home, "sessions"))
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i, ledger := range []*RLMChildLedger{a, b} {
		wg.Add(1)
		go func(i int, ledger *RLMChildLedger) {
			defer wg.Done()
			results <- ledger.Append(map[string]any{"op": "spawn", "at": "now", "childId": string(rune('a' + i)), "parent": "/parent", "child": "/child", "name": "child", "depth": 1})
		}(i, ledger)
	}
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatalf("got %d successful spawns, want 1", success)
	}
	edges, errs, err := a.Read()
	if err != nil || len(errs) != 0 || len(edges) != 1 {
		t.Fatalf("read: %v %v %v", edges, errs, err)
	}
}

func TestOldRegistrySeedsLedgerAndMetadata(t *testing.T) {
	home := t.TempDir()
	sessions := filepath.Join(home, "sessions")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(sessions, "parent.jsonl")
	if err := os.WriteFile(parent, []byte(`{"id":"parent-id"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "session-artifacts", "parent-id")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	code := "prompt code"
	entry := LegacyRLMSubagentEntry{ChildID: "child-id", SessionName: "child", SessionFile: filepath.Join(home, "child.jsonl"), Status: "running", ParentSessionFile: parent, SpawnCode: &code}
	payload, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rlm-subagents.jsonl")
	if err = os.WriteFile(path, append(payload, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err = importOldRegistries(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	ledger := NewRLMChildLedger(home, sessions)
	edges, errs, err := ledger.Read()
	if err != nil || len(errs) != 0 || len(edges) != 1 || edges[0].ChildID != "child-id" {
		t.Fatalf("ledger: %v %v %v", edges, errs, err)
	}
	rows := readImportedLegacyRegistry(home, parent)
	if len(rows) != 1 || rows[0].SpawnCode == nil || *rows[0].SpawnCode != code {
		t.Fatalf("metadata: %+v", rows)
	}
	if err = importOldRegistries(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	edges, _, err = ledger.Read()
	if err != nil || len(edges) != 1 {
		t.Fatalf("repeat: %v %v", edges, err)
	}
}

func TestSubagentDisplayImportAndTombstone(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "session-artifacts", "parent", "sub-child")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	entry := RLMSubagentDisplayEntry{Type: "rlm_subagent", ChildID: "child", SessionDir: dir, Status: "running"}
	payload, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rlm-subagent.json")
	if err = os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err = importSubagentDisplays(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	entry.Status = "deleted"
	if ok, err := WriteRLMSubagentDisplay(home, entry); err != nil || !ok {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if err = os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err = importSubagentDisplays(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	entry.Status = "running"
	if ok, err := WriteRLMSubagentDisplay(home, entry); err != nil || ok {
		t.Fatalf("resurrect: %v %v", ok, err)
	}
	got := ReadRLMSubagentDisplay(home, dir)
	if got == nil || got.Status != "deleted" {
		t.Fatalf("got %+v", got)
	}
}

func TestLedgerDatabaseImportIdempotent(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, RLM_LEDGER_DIR)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const line = `{"v":1,"op":"spawn","at":"now","childId":"a","parent":"/p","child":"/c","depth":1,"name":"n"}` + "\n"
	path := filepath.Join(dir, "abc.jsonl")
	if err := os.WriteFile(path, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := importLedgerEvents(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	if err := importLedgerEvents(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	edges, errs, err := readLedgerRows(d.DB, path)
	if err != nil || len(errs) != 0 || len(edges) != 1 {
		t.Fatalf("read: %v %v %v", edges, errs, err)
	}
}
