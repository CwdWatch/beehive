package daemon

import (
	"context"
	"github.com/csmoke66/beehive/internal/core"
	"strings"
	"testing"
)

// A subagent relaunched without its parent's limit used the default depth and spawned below the
// root's maximum; admission now reads the limit from the root session file.
func TestSpawnAdmissionUsesRootDepthLimit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	root := "root"
	child := "child"
	rootRows := `{"type":"session","version":3,"id":"root","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}
{"type":"custom","id":"d","timestamp":"2026-01-01T00:00:01.000Z","customType":"rlm_max_depth_state","data":{"maxDepth":1}}
`
	childRows := `{"type":"session","version":3,"id":"child","timestamp":"2026-01-01T00:00:02.000Z","cwd":"/work","parentSession":"` + root + `","rlmDepth":1}
`
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(rootRows), "\n")
	if err := transcripts.Create(context.Background(), root, rows[0]); err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), root, rows[1:]...); err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), child, strings.TrimSpace(childRows)); err != nil {
		t.Fatal(err)
	}
	host := &SupervisorChildSessions{}
	_, err = host.checkDepthLimit(ParentIdentity{RLMDepth: 0, RLMMaxDepth: 3, SessionFile: &child})
	if err == nil || !strings.Contains(err.Error(), "depth") {
		t.Fatalf("spawn admitted beyond the root's limit: %v", err)
	}
}
