package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSessionDiscoveryKeepsParentComponentsInCWD(t *testing.T) {
	dir := t.TempDir()
	headerCWD := dir + "/child/../project"
	path := filepath.Join(dir, "saved.jsonl")
	data, err := json.Marshal(map[string]string{"id": "saved", "timestamp": "t", "cwd": headerCWD})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(dir, "project")
	if got := FindMostRecentSessionForCWD(dir, cwd); got != nil {
		t.Fatalf("found local session %q for %q", *got, cwd)
	}
	want := ResolvedSession{Kind: "Global", Path: path, CWD: headerCWD}
	if got, err := ResolveSessionPath("saved", cwd, dir); err != nil || got != want {
		t.Fatalf("resolved %+v (%v), want %+v", got, err, want)
	}
	if got := FindMostRecentSessionForCWD(dir, dir+"//./child/../project/"); got == nil || *got != path {
		t.Fatalf("did not find session with equivalent directory spelling")
	}
}
