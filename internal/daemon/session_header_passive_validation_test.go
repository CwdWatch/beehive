package daemon

import (
	"context"

	"github.com/csmoke66/beehive/internal/core"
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
			t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
			path := "valid"
			line := `{"type":"session","id":"valid","timestamp":"2020-01-01T00:00:00Z","cwd":"/tmp"` + tc.extra + "}\n"
			transcripts, err := core.DefaultTranscripts()
			if err != nil {
				t.Fatal(err)
			}
			if err := transcripts.Create(context.Background(), path, line); err != nil {
				t.Fatal(err)
			}
			_, ok := ReadSessionInfo(path)
			if ok != tc.valid {
				t.Fatalf("ReadSessionInfo valid = %v, want %v", ok, tc.valid)
			}
		})
	}
}
