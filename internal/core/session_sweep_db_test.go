package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestPersistedMaxDepthFromTranscriptDatabase(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	store, err := DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.Create(ctx, "root", `{"type":"session","id":"root"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, "root", `{"type":"custom","customType":"rlm_max_depth_state","data":{"maxDepth":3}}`, `{"type":"custom","customType":"other"}`, `{"type":"custom","customType":"rlm_max_depth_state","data":{"maxDepth":7}}`); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(home, "sessions", "root.jsonl")
	got := PersistedRlmMaxDepth(&log)
	if got == nil || *got != 7 {
		t.Fatalf("depth = %v", got)
	}
}

func TestSessionSweepImporterIdempotent(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "session-artifacts", "root")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"workflow-policy.json": `{"runnerModel":"x","allowedModels":[],"effort":null}`, "subagent-policy.json": `{"allowedModels":["x"]}`, "prompt-segments.json": `{"defaults":{},"added":{"x":"y"}}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := importSessionSweep(context.Background(), home, d); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"workflow_run_policies", "session_subagent_policies", "session_prompt_segments"} {
		var n int
		if err := d.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s: %d %v", table, n, err)
		}
	}
	if _, err := os.Stat(filepath.Join(db.LegacyDir(home, "session-sweep"), "root", "workflow-policy.json")); err != nil {
		t.Fatal(err)
	}
}
