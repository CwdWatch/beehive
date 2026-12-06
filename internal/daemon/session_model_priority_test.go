package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSavedSessionModelProjectionPriority(t *testing.T) {
	const header = `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n"
	tests := []struct {
		name, rows string
		want       *[2]string
	}{
		{"assistant supersedes model change", `{"type":"model_change","id":"a","timestamp":"t","provider":"p1","modelId":"m1"}` + "\n" + `{"type":"message","id":"b","timestamp":"t","message":{"role":"assistant","provider":"p2","model":"m2"}}` + "\n", &[2]string{"p2", "m2"}},
		{"model change supersedes assistant", `{"type":"message","id":"a","timestamp":"t","message":{"role":"assistant","provider":"p1","model":"m1"}}` + "\n" + `{"type":"model_change","id":"b","timestamp":"t","provider":"p2","modelId":"m2"}` + "\n", &[2]string{"p2", "m2"}},
		{"incomplete assistant and user do not supersede", `{"type":"model_change","id":"a","timestamp":"t","provider":"p1","modelId":"m1"}` + "\n" + `{"type":"message","id":"b","timestamp":"t","message":{"role":"assistant","provider":"p2"}}` + "\n" + `{"type":"message","id":"c","timestamp":"t","message":{"role":"user","provider":"p3","model":"m3"}}` + "\n", &[2]string{"p1", "m1"}},
		{"physical order not parent chain", `{"type":"model_change","id":"a","timestamp":"t","provider":"p1","modelId":"m1"}` + "\n" + `{"type":"model_change","id":"b","parentId":"other","timestamp":"t","provider":"p2","modelId":"m2"}` + "\n", &[2]string{"p2", "m2"}},
		{"empty identity is retained", `{"type":"model_change","id":"a","timestamp":"t","provider":"","modelId":""}` + "\n", &[2]string{"", ""}},
		{"missing identity rejects scan", `{"type":"model_change","id":"a","timestamp":"t","provider":"p"}` + "\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			if err := os.WriteFile(path, []byte(header+tt.rows), 0600); err != nil {
				t.Fatal(err)
			}
			got, ok := ReadSessionInfo(path)
			if tt.want == nil {
				if ok {
					t.Fatalf("invalid model change accepted: %#v", got)
				}
				return
			}
			if !ok || got.Model == nil || *got.Model != *tt.want {
				t.Fatalf("model = %v, ok = %v; want %v", got.Model, ok, *tt.want)
			}
		})
	}
}
