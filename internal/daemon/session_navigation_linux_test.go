package daemon

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestSessionNavigationRejectsNonRegularTranscripts(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "saved.jsonl")
	if err := os.WriteFile(source, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "imports")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dest, "saved.jsonl")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	nav := sessionNavigation{SessionDir: dest, AgentDir: dir}
	if _, err := nav.prepareSwitchSession(socket, nil); err == nil || err.Error() != "Saved session path is not a regular file: "+socket {
		t.Errorf("switch: %v", err)
	}
	if _, err := nav.prepareImportJSONL(socket, nil); err == nil || err.Error() != "File not found: "+socket {
		t.Errorf("import source: %v", err)
	}
	if _, err := nav.prepareImportJSONL(source, nil); err == nil || err.Error() != "Saved session path is not a regular file: "+socket {
		t.Errorf("import destination: %v", err)
	}
}
