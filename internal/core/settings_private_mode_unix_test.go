//go:build unix

package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSettingsRewriteHonorsRestrictiveUmask(t *testing.T) {
	root := os.Getenv("BEEHIVE_TEST_SETTINGS_UMASK_ROOT")
	if root == "" {
		root = t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "settings.json"), []byte(`{"defaultProvider":"old"}`), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", `umask 0377; exec "$@"`, "sh", os.Args[0], "-test.run=^TestSettingsRewriteHonorsRestrictiveUmask$")
		cmd.Env = append(os.Environ(), "BEEHIVE_TEST_SETTINGS_UMASK_ROOT="+root)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("isolated umask test: %v\n%s", err, output)
		}
		return
	}
	storage := NewFileSettingsStorage(root, root)
	manager := NewSettingsManager(storage)
	if err := manager.SetDefaultProvider("new"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0400 {
		t.Fatalf("rewritten settings mode = %04o, want 0400", got)
	}
	fresh := NewSettingsManager(storage)
	if got := fresh.GetDefaultProvider(); got == nil || *got != "new" {
		t.Fatalf("rewritten provider = %v, want new", got)
	}
}
