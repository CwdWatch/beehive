package core

import (
	"path/filepath"
	"testing"
)

func TestSessionArtifactDirForLog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	tests := []struct {
		log, want string
		valid     bool
	}{
		{"/agent/sessions/abc.jsonl", "/agent/session-artifacts/abc", true},
		{"sessions/abc.jsonl", "session-artifacts/abc", true},
		{"./abc.jsonl", "session-artifacts/abc", true},
		{"sessions/.hidden", "session-artifacts/.hidden", true},
		{"sessions/.hidden.jsonl", "session-artifacts/.hidden", true},
		{"abc.jsonl", filepath.Join(home, "session-artifacts", "abc"), true},
		{"/abc.jsonl", "", false},
		{"/", "", false},
		{"", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.log, func(t *testing.T) {
			got := SessionArtifactDirForLog(tt.log)
			policyDir, err := sessionArtifactDirForLog(tt.log)
			if !tt.valid {
				if got != nil || err == nil {
					t.Fatalf("got %v, policy %q, err %v; want no artifact", got, policyDir, err)
				}
				return
			}
			want := filepath.FromSlash(tt.want)
			if got == nil || *got != want || err != nil || policyDir != want {
				t.Fatalf("got %v, policy %q, err %v; want %q", got, policyDir, err, want)
			}
		})
	}
}
