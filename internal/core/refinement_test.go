package core

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/db"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveHarnessStateWritesRustKindOrder(t *testing.T) {
	path, err := SaveHarnessState(t.TempDir(), HarnessState{Schema: 1})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{
  "schema": 1,
  "entries": {
    "prompt": {},
    "memory": {},
    "skill": {},
    "subagent": {},
    "factory": {}
  },
  "refinements": []
}
`
	if string(data) != want {
		t.Fatalf("harness state = %s, want %s", data, want)
	}
}

func TestRefinementHistoryPreservesOnlyStoredCreatedAt(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "harness")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	rows := `{"id":"rust","summary":"summary","rationale":"reason","expectedOutcome":"outcome","appliedEdits":[],"harnessStatePath":"state"}` + "\n" + `{"id":"go","summary":"summary","rationale":"reason","expectedOutcome":"outcome","appliedEdits":[],"harnessStatePath":"state","createdAt":"2026-01-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(GetRefinementHistoryPath(dir), []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := importRefinementHistory(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	if err := importRefinementHistory(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	got := LoadGlobalRefinementHistory(dir)
	if len(got) != 2 {
		t.Fatalf("loaded %d rows", len(got))
	}
	for i, want := range []string{"", "2026-01-01T00:00:00Z"} {
		data, err := json.Marshal(got[i])
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		raw, exists := fields["createdAt"]
		if (want == "") != !exists {
			t.Fatalf("row %d: createdAt = %s, present %v", i, raw, exists)
		}
		if want != "" {
			var value string
			if err := json.Unmarshal(raw, &value); err != nil || value != want {
				t.Fatalf("row %d: timestamp %s (%v)", i, raw, err)
			}
		}
	}
}
