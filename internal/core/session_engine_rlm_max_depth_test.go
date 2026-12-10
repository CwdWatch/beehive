package core

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// A subagent reopened after a restart fell back to the default depth 2 and could spawn its own
// subagents although its root session had set a maximum depth of 1.
func TestReopenedSubagentKeepsRootMaxDepth(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	root := filepath.Join(dir, "root.jsonl")
	child := filepath.Join(dir, "child.jsonl")
	rootRows := `{"type":"session","version":3,"id":"root","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}
{"type":"custom","id":"d","timestamp":"2026-01-01T00:00:01.000Z","customType":"rlm_max_depth_state","data":{"maxDepth":1}}
`
	childRows := `{"type":"session","version":3,"id":"child","timestamp":"2026-01-01T00:00:02.000Z","cwd":"/work","parentSession":"` + root + `","rlmDepth":1}
`
	store, err := DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(strings.TrimSpace(rootRows), "\n")
	if err := store.Create(context.Background(), "root", parts[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), "root", parts[1]); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), "child", strings.TrimSpace(childRows)); err != nil {
		t.Fatal(err)
	}
	depth, source := ResolveRlmMaxDepth(&child, nil, dir, dir)
	if depth != 1 || source != "inherited" {
		t.Fatalf("max depth = %d (%s), want 1 (inherited)", depth, source)
	}
}
