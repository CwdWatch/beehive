package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionLoaderRequiresValidFirstHeader(t *testing.T) {
	for _, content := range []string{
		`{"type":"session"}` + "\n",
		`{"type":"custom","customType":"x"}` + "\n" + `{"type":"session","id":"abc","timestamp":"now","cwd":"/"}` + "\n",
	} {
		path := filepath.Join(t.TempDir(), "session.jsonl")
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		entries, err := loadEntriesFromFile(path, false)
		if err != nil || len(entries) != 0 {
			t.Fatalf("entries=%v err=%v", entries, err)
		}
		if got := LoadSessionJSONLEntries(path, false); len(got) != 0 {
			t.Fatalf("raw entries=%s", got)
		}
	}
}

func TestRepairTerminatedMalformedTail(t *testing.T) {
	header := `{"type":"session","id":"abc","timestamp":"now","cwd":"/"}` + "\n"
	for _, tail := range []string{`{"broken":` + "\n", `{} trailing` + "\n"} {
		path := filepath.Join(t.TempDir(), "session.jsonl")
		original := header + tail
		if err := os.WriteFile(path, []byte(original), 0600); err != nil {
			t.Fatal(err)
		}
		RepairSessionJSONLDamage(path)
		got, err := os.ReadFile(path)
		if err != nil || string(got) != header {
			t.Fatalf("content=%q err=%v", got, err)
		}
		backups, err := filepath.Glob(path + ".pre-rewrite-*")
		if err != nil || len(backups) != 1 {
			t.Fatalf("backups=%v err=%v", backups, err)
		}
		backup, err := os.ReadFile(backups[0])
		if err != nil || string(backup) != original {
			t.Fatalf("backup=%q err=%v", backup, err)
		}
	}
}

func TestOpenRepairsMalformedTailBeforeNextAction(t *testing.T) {
	dir := t.TempDir()
	manager := Persisted(dir, dir)
	if _, err := manager.AppendSessionInfo("before"); err != nil {
		t.Fatal(err)
	}
	path := *manager.GetSessionFile()
	clean, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	original := string(clean) + "{broken\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	reopened := OpenSession(dir, dir, path)
	if _, err := reopened.AppendSessionInfo("after"); err != nil {
		t.Fatal(err)
	}
	backups, err := filepath.Glob(path + ".pre-rewrite-*")
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups=%v err=%v", backups, err)
	}
	backup, err := os.ReadFile(backups[0])
	if err != nil || string(backup) != original {
		t.Fatalf("backup=%q err=%v", backup, err)
	}
	entries, err := loadEntriesFromFile(path, false)
	if err != nil || len(entries) != 3 || entries[2].Type != "session_info" || string(entries[2].Fields.Values["name"]) != `"after"` {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
}

func TestRepairRejectsInvalidHeader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	original := "{\"type\":\"session\"}\n{broken\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	RepairSessionJSONLDamage(path)
	got, err := os.ReadFile(path)
	if err != nil || string(got) != original {
		t.Fatalf("content=%q err=%v", got, err)
	}
}
