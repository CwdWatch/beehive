package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestAgentSessionRebuildAdoptsBranchesBeforeAndAfterBuild(t *testing.T) {
	dir := t.TempDir()
	engine := &AgentSessionEngine{}
	manager := core.NewSessionManager(dir)
	live := &core.SessionEngine{Session: &core.AgentSession{Session: manager, CompactAutoRefine: &core.CompactAutoRefineState{}}, GoalDriver: core.NewGoalDriver()}
	for i, message := range []string{"before build", "after build"} {
		branch := NewSessionFile(dir, nil, 0)
		branch.AppendMessage(json.RawMessage(fmt.Sprintf(`{"role":"user","content":%q,"timestamp":42}`, message)), "1970-01-01T00:00:00.042Z")
		if err := engine.RebuildSessionContext(branch.BranchFileEntries(), core.GoalBranchReloadSameTimeline); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := engine.Session(context.Background(), func(context.Context) (any, error) { return live, nil }); err != nil {
				t.Fatal(err)
			}
		}
		got := manager.ActiveContext().Messages
		wire, _ := json.Marshal(got)
		if len(got) != 1 || !strings.Contains(string(wire), message) {
			t.Fatalf("branch %q not adopted: %+v", message, got)
		}
	}
}

func TestSetSessionContextValidatesBeforeUnavailable(t *testing.T) {
	for _, state := range []struct {
		name             string
		busy, compacting bool
	}{
		{"busy", true, false}, {"compacting", false, true},
	} {
		t.Run(state.name, func(t *testing.T) {
			worker := &Worker{Core: &SessionCore{Busy: state.busy, Compacting: state.compacting}}
			setCreatedForTest(worker)
			response := worker.HandleSetSessionContext(json.RawMessage(`{"messages":[{"role":"user","content":"ok"},{"role":"bogus"}]}`))
			if response.Success || response.Error == nil || !strings.HasPrefix(*response.Error, "Invalid message 2:") {
				t.Fatalf("expected invalid message before unavailable state, got %+v", response)
			}
		})
	}
}
