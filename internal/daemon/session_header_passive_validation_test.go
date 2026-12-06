package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPassiveSessionHeaderKnownFieldValidation(t *testing.T) {
	cases := []struct {
		name, extra string
		valid       bool
	}{
		{"omitted", "", true},
		{"nulls", `,"version":null,"parentSession":null,"rlmDepth":null,"git":null`, true},
		{"git object", `,"git":{"repoUrl":null,"commit":"abc","branch":"main","extra":42}`, true},
		{"git scalar", `,"git":1`, false},
		{"git array", `,"git":[]`, false},
		{"git field invalid", `,"git":{"branch":42}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			line := `{"type":"session","id":"valid","timestamp":"2020-01-01T00:00:00Z","cwd":"/tmp"` + tc.extra + "}\n"
			if err := os.WriteFile(path, []byte(line), 0600); err != nil {
				t.Fatal(err)
			}
			_, ok := ReadSessionInfo(path)
			if ok != tc.valid {
				t.Fatalf("ReadSessionInfo valid = %v, want %v", ok, tc.valid)
			}
		})
	}
}
