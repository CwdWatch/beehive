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

func TestPackagedVersionFallsBackForInvalidManifest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_PACKAGE_DIR", dir)
	for _, manifest := range []string{`{"Version":"1.2.3"}`, "{\"version\":\"1.2.3\",\"other\":\"\xff\"}", `{"version":42}`} {
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
		if got := PackagedVersion(); got != Version {
			t.Fatalf("manifest %q: got %q, want %q", manifest, got, Version)
		}
	}
}

func TestRequireAgentDirDiagnostic(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv(EnvAgentDir, "")
	err := RequireAgentDir()
	if err == nil || err.Error() != "HOME or BEEHIVE_CODING_AGENT_DIR is required for agent settings" {
		t.Fatalf("unexpected diagnostic: %v", err)
	}
	t.Setenv(EnvAgentDir, t.TempDir())
	if err := RequireAgentDir(); err != nil {
		t.Fatalf("agent directory override: %v", err)
	}
}
