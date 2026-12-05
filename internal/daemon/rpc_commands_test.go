package daemon

import (
	"reflect"
	"testing"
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

func TestRPCCompactionFrameIncludesInstructions(t *testing.T) {
	instructions := "keep details"
	frame := RPCCompactionFrame("compaction_start", &instructions, nil)
	if frame["customInstructions"] != instructions {
		t.Fatalf("customInstructions = %#v, want %q", frame["customInstructions"], instructions)
	}
}
