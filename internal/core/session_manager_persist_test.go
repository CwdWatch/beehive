package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestAtomicWriteTruncatesStaleTempFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	temp := fmt.Sprintf("%s.tmp%d", path, os.Getpid())
	if err := os.WriteFile(temp, []byte("old incomplete bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(path, []byte("complete")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "complete" {
		t.Fatalf("content=%q", data)
	}
}

func TestPersistEntryRewritesMissingFileAndPreservesLongerHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	header, err := makeSessionFileEntry("session", entryBase{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, err := makeSessionFileEntry("session_info", entryBase{id: "info"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entries := []types.FileEntry{header, info}
	manager := &SessionManager{sessionFile: &path, persist: true, flushed: true, fileEntries: entries}
	if err := manager.persistEntry(1); err != nil {
		t.Fatal(err)
	}
	want := serializeSessionEntry(entries[0]) + "\n" + serializeSessionEntry(entries[1]) + "\n"
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("recovered file=%q err=%v, want %q", got, err, want)
	}
	old := want + "unparseable historical row\n"
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	manager.flushed = false
	if err := manager.persistEntry(1); err != nil {
		t.Fatal(err)
	}
	backups, err := filepath.Glob(path + ".pre-rewrite-*")
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups=%v err=%v", backups, err)
	}
	backup, err := os.ReadFile(backups[0])
	if err != nil || string(backup) != old {
		t.Fatalf("backup=%q err=%v, want %q", backup, err, old)
	}
	got, err = os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("rewritten file=%q err=%v, want %q", got, err, want)
	}
}

func TestBuildIndexRetainsExplicitEmptyLabel(t *testing.T) {
	manager := &SessionManager{fileEntries: []types.FileEntry{{
		Type: "label", ID: "label-row", Timestamp: "2025-01-01T00:00:00Z",
		Fields: types.OrderedObject{Values: map[string]json.RawMessage{
			"targetId": json.RawMessage(`"target"`), "label": json.RawMessage(`""`),
		}},
	}}}
	manager.buildIndex()
	label, ok := manager.labelsByID["target"]
	if !ok || label != "" {
		t.Fatalf("empty label was not retained: value=%q present=%v", label, ok)
	}
	if manager.labelTimestampsByID["target"] != "2025-01-01T00:00:00Z" {
		t.Fatalf("label timestamp=%q", manager.labelTimestampsByID["target"])
	}
}

func TestForkFromNeverRewritesTornSource(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "torn.jsonl")
	content := "{\"type\":\"session\",\"version\":3,\"id\":\"torn-head\",\"timestamp\":\"2024-01-01T00:00:00.000Z\",\"cwd\":\"/tmp\"}\n" +
		"{\"type\":\"custom\",\"customType\":\"kept\",\"data\":{},\"id\":\"keep1\",\"parentId\":null,\"timestamp\":\"2024-01-01T00:00:00.000Z\"}\n" +
		"{\"type\":\"custo"
	if err := os.WriteFile(source, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	fork, err := ForkFrom(source, dir, filepath.Join(dir, "fork-sessions"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(source)
	if err != nil || string(got) != content {
		t.Fatalf("source changed: %q, err=%v", got, err)
	}
	if fork.GetEntryByID("keep1") == nil {
		t.Fatal("fork omitted the complete row before the torn tail")
	}
	if fork.GetSessionFile() == nil || *fork.GetSessionFile() == source {
		t.Fatal("fork must use a separate session file")
	}
}
