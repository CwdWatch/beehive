package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionCreateAndRewriteKeepPrivateModes(t *testing.T) {
	root := t.TempDir()
	referenceDir := filepath.Join(root, "reference")
	if err := os.Mkdir(referenceDir, 0700); err != nil {
		t.Fatal(err)
	}
	referenceFile := filepath.Join(root, "reference.jsonl")
	f, err := os.OpenFile(referenceFile, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	mode := func(path string) os.FileMode {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	store := NewSessionFile(root, nil, 0)
	store.Path = filepath.Join(root, "sessions", "project", "session.jsonl")
	if _, err := store.PersistEntry("session_info", nil, "t"); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(root, "sessions"), filepath.Dir(store.Path)} {
		if got, want := mode(dir), mode(referenceDir); got != want {
			t.Errorf("directory %s mode = %04o, want %04o", dir, got, want)
		}
	}
	for _, stage := range []string{"create", "rewrite"} {
		if stage == "rewrite" {
			if err := store.Rewrite(); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := mode(store.Path), mode(referenceFile); got != want {
			t.Errorf("%s session mode = %04o, want %04o", stage, got, want)
		}
	}
}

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

func TestWindowedSessionStateAfterAppendAndHydration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"session","version":3,"id":"fixture","timestamp":"t","cwd":"/"}` + "\n" +
		`{"type":"session_state","id":"root","parentId":null,"timestamp":"t","state":{"status":"archived"}}` + "\n" +
		`{"type":"message","id":"msg","parentId":"root","timestamp":"t","message":{"role":"user","content":"hello","timestamp":1}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFileWindowed(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.ClearWindowView)
	window, ok := store.windowView()
	if !ok {
		t.Fatal("fixture did not open a window")
	}
	store.AppendSessionState("active")
	if got := store.SessionState(); got == nil || *got != "active" {
		t.Fatalf("windowed state = %v, want active", got)
	}
	full, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	full.mergeWindowTail(store.Entries[window.LoadedEntries:])
	store.Entries, store.byID, store.chain = full.Entries, full.byID, full.chain
	store.ClearWindowView()
	if got := store.SessionState(); got == nil || *got != "active" {
		t.Fatalf("hydrated state = %v, want active", got)
	}
}

func TestRustSessionHeaderSurvivesRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	original := `{"type":"session","version":3,"id":"fixture","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work","parentSession":"parent","rlmDepth":1,"git":{"repoUrl":"https://example.com/repo","commit":"abc","branch":"main"},"model":{"provider":"openai","id":"example"},"custom":true}` + "\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != original {
		t.Fatalf("rewrite = %s, want %s", got, original)
	}
}
