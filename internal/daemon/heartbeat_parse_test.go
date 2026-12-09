package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestHeartbeatParseDispatch(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "synthetic"}, nil)
	worker.Core.Created = true
	line, err := json.Marshal(map[string]any{"type": "command", "id": "test", "protocol": CurrentProtocolInfo(), "command": map[string]any{"type": "heartbeat_parse", "activeSessionId": "synthetic", "text": "every 2h check --follow-up"}})
	if err != nil {
		t.Fatal(err)
	}
	command, err := ParseDaemonCommandLine(string(line))
	if err != nil {
		t.Fatal(err)
	}
	response := worker.DispatchCommand(context.Background(), command.Type, command.Command)
	if !response.Success {
		t.Fatalf("parse failed: %+v", response)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"action": "set", "schedule": "every 2h", "instruction": "check", "deliveryMode": "follow_up"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	invalid := worker.DispatchCommand(context.Background(), "heartbeat_parse", json.RawMessage(`{"text":"--every 5m"}`))
	if invalid.Success {
		t.Fatalf("expected invalid command to fail: %+v", invalid)
	}
}
