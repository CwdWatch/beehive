package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveWebCommandPortUsesConfiguredDaemonPort(t *testing.T) {
	agentDir := t.TempDir()
	settings := filepath.Join(agentDir, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"webServer":{"port":17991}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveWebCommandPort(webCommandArgs{}, t.TempDir(), agentDir); got != 17991 {
		t.Fatalf("configured web port = %d, want 17991", got)
	}
	explicitPort := uint16(19001)
	if got := resolveWebCommandPort(webCommandArgs{port: &explicitPort}, t.TempDir(), agentDir); got != explicitPort {
		t.Fatalf("explicit web port = %d, want %d", got, explicitPort)
	}
}
