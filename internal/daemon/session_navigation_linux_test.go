package daemon

import (
	"net"
	"path/filepath"
	"testing"
)

func TestSessionNavigationRejectsNonRegularTranscripts(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "saved.jsonl")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	nav := sessionNavigation{SessionDir: dir, AgentDir: dir}
	if _, err := nav.prepareImportJSONL(socket, nil); err == nil {
		t.Fatal("imported a socket")
	}
}
