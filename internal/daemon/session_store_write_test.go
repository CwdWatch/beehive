package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPersistAppendedSeparatesUnterminatedSessionTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	original := `{"type":"session","version":3,"id":"fixture","timestamp":"t","cwd":"/"}` + "\n" + `{"type":"session_info","id":"root","parentId":null,"timestamp":"t","name":"old"}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	start := len(store.Entries)
	id := store.AppendSessionInfo("new")
	if err := store.PersistAppended(start); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	branch := reopened.Branch()
	if len(branch) != 2 || branch[0].ID != "root" || branch[1].ID != id {
		t.Fatalf("reopened branch = %+v, want root then %s", branch, id)
	}
}
