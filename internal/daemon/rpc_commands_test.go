package daemon

import (
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestRPCCompactionFrameOmitsAbsentOptionals(t *testing.T) {
	start := RPCCompactionFrame("compaction_start", nil, nil)
	wantStart := map[string]any{"type": "compaction_start", "reason": "requested"}
	if !reflect.DeepEqual(start, wantStart) {
		t.Fatalf("start frame = %#v, want %#v", start, wantStart)
	}
	result := map[string]any{"tokensBefore": 12}
	end := RPCCompactionFrame("compaction_end", nil, result)
	wantEnd := map[string]any{"type": "compaction_end", "reason": "requested", "result": result, "aborted": false, "willRetry": false}
	if !reflect.DeepEqual(end, wantEnd) {
		t.Fatalf("end frame = %#v, want %#v", end, wantEnd)
	}
}

func TestRPCSessionActionsSnapshotAndQueueModeNames(t *testing.T) {
	instance := agent.NewAgent(agent.AgentOptions{})
	state := agent.AgentStateSnapshot{IsStreaming: true}
	got := rpcSessionActionsSnapshot(instance, state)
	want := map[string]any{
		"queuedCount": 0,
		"steering":    []string{},
		"followUps":   []string{},
		"active":      map[string]any{"kind": "turn", "phase": "running"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot=%#v want=%#v", got, want)
	}
	for _, test := range []struct {
		mode agent.QueueMode
		want string
	}{{agent.QueueAll, "all"}, {agent.QueueOneAtATime, "one-at-a-time"}} {
		got, ok := rpcQueueModeWireName(test.mode)
		if !ok || got != test.want {
			t.Fatalf("mode %v = %q, %v; want %q", test.mode, got, ok, test.want)
		}
	}
	if _, ok := rpcQueueModeWireName(agent.QueueMode(255)); ok {
		t.Fatal("invalid queue mode was accepted")
	}
}

func TestRPCCompactionFrameIncludesInstructions(t *testing.T) {
	instructions := "keep details"
	frame := RPCCompactionFrame("compaction_start", &instructions, nil)
	if frame["customInstructions"] != instructions {
		t.Fatalf("customInstructions = %#v, want %q", frame["customInstructions"], instructions)
	}
}
