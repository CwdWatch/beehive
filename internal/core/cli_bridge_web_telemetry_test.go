package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/telemetry"
)

func TestCliBridgeWebTelemetryHonorsLocalMirror(t *testing.T) {
	t.Setenv("BEEHIVE_OFFLINE", "0")
	t.Setenv("DO_NOT_TRACK", "0")
	t.Setenv("BEEHIVE_TELEMETRY", "1")
	tests := []struct {
		name     string
		settings string
		wantFile bool
	}{
		{name: "default enabled", wantFile: true},
		{name: "disabled by setting", settings: `{"telemetry":{"localMirror":false}}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cwd, agentDir := t.TempDir(), t.TempDir()
			if test.settings != "" {
				if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(test.settings), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			client := CliBridgeWebTelemetryClient(cwd, agentDir)
			telemetry.WebCredentialFlowFinished{Flow: "provider_login", Outcome: "status"}.Track(client)
			if err := client.Shutdown(context.Background()); err != nil {
				t.Fatal(err)
			}
			_, err := os.Stat(filepath.Join(agentDir, "telemetry.jsonl"))
			if test.wantFile && err != nil {
				t.Fatalf("local mirror file: %v", err)
			}
			if !test.wantFile && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("local mirror file error = %v, want not-exist", err)
			}
		})
	}
}
