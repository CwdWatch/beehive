package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionScanNullModelIdentity(t *testing.T) {
	const header = `{"type":"session","id":"session","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n"
	const change = `{"type":"model_change","id":"m1","timestamp":"2026-01-01T00:00:00.000Z","provider":"p","modelId":"original"}` + "\n"
	cases := []struct {
		name, row string
		valid     bool
	}{
		{"assistant null provider", `{"type":"message","id":"m2","timestamp":"2026-01-01T00:00:00.000Z","message":{"role":"assistant","provider":null,"model":"other"}}`, true},
		{"model change null identity", `{"type":"model_change","id":"m2","timestamp":"2026-01-01T00:00:00.000Z","provider":null,"modelId":"other"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			if err := os.WriteFile(path, []byte(header+change+tc.row+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			info, ok := ReadSessionInfo(path)
			if ok != tc.valid {
				t.Fatalf("valid = %v, want %v", ok, tc.valid)
			}
			if ok && (info.Model == nil || *info.Model != [2]string{"p", "original"}) {
				t.Fatalf("model = %v, want original", info.Model)
			}
		})
	}
}
