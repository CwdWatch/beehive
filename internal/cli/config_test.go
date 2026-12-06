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

func TestInvalidUTF8ConfigOverridesAreIgnored(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(EnvAgentDir, "\xff")
	if got, want := GetAgentDir(), filepath.Join(home, ConfigDirName); got != want {
		t.Fatalf("agent directory = %q, want %q", got, want)
	}
	t.Setenv("HOME", "")
	if err := RequireAgentDir(); err == nil {
		t.Fatal("invalid agent directory override should not satisfy requirement")
	}
	t.Setenv(EnvSessionDir, "\xff")
	t.Setenv(EnvLegacySessionDir, "/legacy")
	if got := GetSessionDirEnvOverride(); got != "/legacy" {
		t.Fatalf("session directory = %q, want legacy override", got)
	}
}

func TestPackagedVersionIgnoresInvalidUTF8PackageDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "\xff")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"version":"from-invalid-path"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_PACKAGE_DIR", dir)
	if got := PackagedVersion(); got == "from-invalid-path" {
		t.Fatalf("read manifest from invalid UTF-8 override: %q", got)
	}
}
