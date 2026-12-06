package cli

import (
	"encoding/hex"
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

func TestWebTokenPersistsUUIDv4(t *testing.T) {
	dir := t.TempDir()
	token, err := webToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := hex.DecodeString(token)
	if err != nil || len(decoded) != 16 || decoded[6]>>4 != 4 || decoded[8]>>6 != 2 {
		t.Fatalf("token %q is not a simple UUID v4", token)
	}
	again, err := webToken(dir)
	if err != nil || again != token {
		t.Fatalf("persisted token = %q, %v; want %q", again, err, token)
	}
}
