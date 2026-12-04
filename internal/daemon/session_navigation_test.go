package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionNavigationPrepareNewAndSwitch(t *testing.T) {
	dir := t.TempDir()
	cwd := t.TempDir()
	n := SessionNavigation{SessionDir: dir, CurrentCWD: cwd}
	fresh, err := n.PrepareNewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.File.Header.CWD != cwd || fresh.File.Header.Version == nil || *fresh.File.Header.Version != 3 {
		t.Fatalf("header: %#v", fresh.File.Header)
	}
	switched, err := n.PrepareSwitchSession(fresh.File.Path, nil)
	if err != nil || switched.File.Header.ID != fresh.File.Header.ID {
		t.Fatalf("switch=%#v err=%v", switched, err)
	}
	missing := filepath.Join(dir, "missing")
	if _, err = n.PrepareSwitchSession(missing, nil); err == nil {
		t.Fatal("missing session accepted")
	}
}
func TestSessionNavigationImportCopiesFile(t *testing.T) {
	dir := t.TempDir()
	cwd := t.TempDir()
	input := filepath.Join(t.TempDir(), "import.jsonl")
	src := SessionNavigation{SessionDir: dir, CurrentCWD: cwd}
	fresh, err := src.PrepareNewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(input, mustSessionBytes(t, fresh.File), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := src.PrepareImportJSONL(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.File.Path == input {
		t.Fatal("import was not copied")
	}
}
func mustSessionBytes(t *testing.T, f *SessionFile) []byte {
	t.Helper()
	b, err := os.ReadFile(f.Path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
