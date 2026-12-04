package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBootstrapVersionRoundTripAndRejectOldSchema(t *testing.T) {
	venv := t.TempDir()
	if e := WriteBootstrapVersion(venv, "sha256:source", nil); e != nil {
		t.Fatal(e)
	}
	version := ReadBootstrapVersion(venv)
	if !BootstrapVersionCurrent(version, "sha256:source", nil) {
		t.Fatalf("version not current: %#v", version)
	}
	path := filepath.Join(venv, bootstrapVersionFile)
	if e := os.WriteFile(path, []byte(`{"schema":9,"runtime":"sha256:source","snapshot":"dill"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if BootstrapVersionCurrent(ReadBootstrapVersion(venv), "sha256:source", nil) {
		t.Fatal("old schema accepted")
	}
}
