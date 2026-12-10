package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"testing"
)

func TestDaemonCoreBuildRegistersSpawnedSessionSemanticEdge(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	t.Setenv("BEEHIVE_KERNEL_PYTHON", filepath.Join(dir, "unused-python"))
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	childDir := filepath.Join(dir, "children", "child")
	if err := os.MkdirAll(childDir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(childDir, "child.jsonl")
	if err := engine.ConfigureRLMIdentity(RlmSessionIdentity{SessionID: new("durable-child"), SessionFile: &file, SemanticSpawn: &SemanticSpawnOrigin{ParentSessionID: new("parent"), SpawnedByRequestID: new("request")}}); err != nil {
		t.Fatal(err)
	}
	model := types.Model{ID: "fixture", Provider: "fixture", Api: "openai-completions"}
	if err := engine.EnsureCoreSessionAsync(t.Context(), model); err != nil {
		t.Fatal(err)
	}
	rows, _, err := core.ReadSemanticEdgeLedger(filepath.Join(childDir, core.SemanticEdgesLedgerFilename))
	if err != nil || len(rows) != 1 {
		t.Fatalf("ledger rows = %d, error = %v", len(rows), err)
	}
	data := rows[0]
	var got core.SemanticEdgeLedgerEvent
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := core.SemanticEdgeLedgerEvent{Type: "session_registered", SessionID: "durable-child", ParentSessionID: new("parent"), SpawnedByRequestID: new("request")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("registration = %s, want %+v", data, want)
	}
}

func TestReplacementIdentityClearsPreviousChildScript(t *testing.T) {
	engine := &AgentSessionEngine{lifecycle: &EngineLifecycle{}, config: AgentEngineConfig{AgentDir: t.TempDir()}}
	script := "fixture-script"
	if err := engine.ConfigureRLMIdentity(RlmSessionIdentity{ChildScript: &script}); err != nil {
		t.Fatal(err)
	}
	if got := engine.BuildWiring().ChildScript; got == nil || *got != script {
		t.Fatalf("initial child script = %v", got)
	}
	if err := engine.ConfigureRLMIdentity(RlmSessionIdentity{}); err != nil {
		t.Fatal(err)
	}
	if got := engine.BuildWiring().ChildScript; got != nil {
		t.Fatalf("scriptless replacement inherited %q", *got)
	}
}

func TestAbortCompactionCancelsManualAndAutomaticRuns(t *testing.T) {
	engine := &AgentSessionEngine{}
	manualCtx, cancelManual := context.WithCancel(context.Background())
	defer cancelManual()
	manual := engine.SetManualCompactionAbort(cancelManual)
	defer engine.clearManualCompactionAbort(manual)
	autoCtx, cancelAuto := context.WithCancel(context.Background())
	defer cancelAuto()
	engine.wiringMu.Lock()
	engine.autoCompactionAbort = &autoCompactionAbortController{cancel: cancelAuto}
	engine.wiringMu.Unlock()

	if !engine.AbortCompaction() {
		t.Fatal("active compaction was not reported")
	}
	for name, ctx := range map[string]context.Context{"manual": manualCtx, "automatic": autoCtx} {
		select {
		case <-ctx.Done():
		default:
			t.Errorf("%s compaction was not cancelled", name)
		}
	}
}

func TestWaitForChildSettleReturnsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (&AgentSessionEngine{}).WaitForChildSettle(ctx); err == nil {
		t.Fatal("expected context cancellation")
	}
}
