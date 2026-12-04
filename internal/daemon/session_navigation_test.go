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

type replacementHooks struct {
	calls []string
	fail  string
}

func (h *replacementHooks) step(name string) error {
	h.calls = append(h.calls, name)
	if h.fail == name {
		return os.ErrPermission
	}
	return nil
}
func (h *replacementHooks) RetireSession() error                     { return h.step("retire") }
func (h *replacementHooks) RebindCWD(string)                         { h.calls = append(h.calls, "cwd") }
func (h *replacementHooks) InstallSession(*SessionFile) error        { return h.step("install") }
func (h *replacementHooks) RestoreSessionModel(string) error         { return h.step("model") }
func (h *replacementHooks) RebuildSessionContext(*SessionFile) error { return h.step("rebuild") }
func (h *replacementHooks) RefreshSessionState() error               { return h.step("refresh") }
func TestRunSessionReplacementOrder(t *testing.T) {
	dir := t.TempDir()
	n := SessionNavigation{SessionDir: dir}
	target, err := n.PrepareNewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	cwd := dir
	target.CWD = &cwd
	hooks := &replacementHooks{}
	if err = n.RunReplacement(target, hooks); err != nil {
		t.Fatal(err)
	}
	want := []string{"retire", "cwd", "install", "model", "rebuild", "refresh"}
	if len(hooks.calls) != len(want) {
		t.Fatalf("calls=%v", hooks.calls)
	}
	for i := range want {
		if hooks.calls[i] != want[i] {
			t.Fatalf("calls=%v", hooks.calls)
		}
	}
}
func TestPersistSessionCWD(t *testing.T) {
	dir := t.TempDir()
	n := SessionNavigation{SessionDir: dir}
	fresh, err := n.PrepareNewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := PersistSessionCWD(fresh.File, dir, false, false)
	if err != nil || got != dir {
		t.Fatalf("cwd=%q err=%v", got, err)
	}
	if _, err = PersistSessionCWD(fresh.File, dir, true, false); err == nil {
		t.Fatal("busy session accepted cwd change")
	}
}
