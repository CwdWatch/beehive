package daemon

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestAttachConnectionStateOmitsAbsentHeartbeat(t *testing.T) {
	got := assembleConnectionState(ConnectionStateInputs{Values: map[string]json.RawMessage{"activeSessionId": json.RawMessage(`"active"`)}})
	if _, ok := got["heartbeat"]; ok {
		t.Fatalf("absent heartbeat must be omitted: %s", got["heartbeat"])
	}
}

func TestAttachSnapshotConnectionStateWireOrder(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Created = true
	response := w.HandleAttach(json.RawMessage(`{"capabilities":["slim_attach"]}`))
	if !response.Success {
		t.Fatalf("attach failed: %#v", response)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Snapshot struct {
			State types.OrderedObject `json:"state"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	if _, ok := data.Snapshot.State.Values["heartbeat"]; ok {
		t.Fatal("attach state unexpectedly contains heartbeat")
	}
	got := data.Snapshot.State.Keys
	want := []string{"activeSessionId", "cwd", "thinkingLevel", "serviceTier", "availableThinkingLevels", "isStreaming", "isCompacting", "isBashRunning", "retryAttempt", "steeringMode", "followUpMode", "sessionId", "leafId", "autoCompactionEnabled", "messageCount", "sessionActions", "compactionCount", "goal", "scopedModels", "activeToolNames"}
	if !slices.Equal(got, want) {
		t.Fatalf("state keys = %v, want %v", got, want)
	}
	getter := w.DispatchCommand(context.Background(), "get_connection_state", nil)
	if !getter.Success {
		t.Fatalf("get_connection_state failed: %#v", getter)
	}
	getterRaw, err := json.Marshal(getter.Data)
	if err != nil {
		t.Fatal(err)
	}
	var getterState map[string]json.RawMessage
	if err := json.Unmarshal(getterRaw, &getterState); err != nil {
		t.Fatal(err)
	}
	for name, leaf := range map[string]json.RawMessage{"attach": data.Snapshot.State.Values["leafId"], "getter": getterState["leafId"]} {
		if string(leaf) != "null" {
			t.Errorf("%s leafId = %q, want null", name, leaf)
		}
	}
}
