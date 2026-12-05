package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/daemon"
)

func TestResolveDaemonSocketPathPrecedence(t *testing.T) {
	t.Setenv(EnvDaemonSocket, "~/from-env.sock")
	flag := "/tmp/from-flag.sock"
	if got := ResolveDaemonSocketPath(&flag); got != flag {
		t.Fatalf("flag: got %q", got)
	}
	if got := ResolveDaemonSocketPath(nil); got != ExpandTildePath("~/from-env.sock") {
		t.Fatalf("env: got %q", got)
	}
	t.Setenv(EnvDaemonSocket, "")
	if got := ResolveDaemonSocketPath(nil); got != daemon.DefaultDaemonSocketPath() {
		t.Fatalf("default: got %q", got)
	}
}

func TestSessionDirEmptyPrimarySuppressesLegacy(t *testing.T) {
	t.Setenv(EnvSessionDir, "")
	t.Setenv(EnvLegacySessionDir, filepath.Join(t.TempDir(), "legacy"))
	if got := GetSessionDirEnvOverride(); got != "" {
		t.Fatalf("empty primary should suppress legacy, got %q", got)
	}
}

func TestPackagedVersionReadsPackageDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"version":" 1.2.3 "}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_PACKAGE_DIR", dir)
	if got := PackagedVersion(); got != "1.2.3" {
		t.Fatalf("got %q", got)
	}
}
