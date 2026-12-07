package daemon

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestCreateAdmissionProjectsDurableValues(t *testing.T) {
	line := `{"type":"create","config":{"cwd":"/work","name":"ignored","models":{"z":9007199254740993,"a":{"y":1e2,"x":-0.0}},"rlmDepth":2},"runtimeMetadata":{"z":9007199254740993,"a":{"y":1e2,"x":-0.0}}}`
	parsed, err := ParseDaemonCommandLine(line)
	if err != nil {
		t.Fatal(err)
	}
	input, err := workerCreateInputFromCommand(&DaemonCommand{Type: parsed.Type, Payload: parsed.Command})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PlanWorkerCreate(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := plan.DurableRest["name"]; ok {
		t.Fatal("config.name must not become the create command name")
	}
	wantKeys := []string{"cwd", "rlmDepth", "models", "runtimeMetadata"}
	if !reflect.DeepEqual(plan.DurableRestKeys, wantKeys) {
		t.Fatalf("keys = %v, want %v", plan.DurableRestKeys, wantKeys)
	}
	want := map[string]json.RawMessage{"models": json.RawMessage(`{"z":9007199254740993,"a":{"y":1e2,"x":-0.0}}`), "runtimeMetadata": json.RawMessage(`{"z":9007199254740993,"a":{"y":1e2,"x":-0.0}}`)}
	for key, value := range want {
		if string(plan.DurableRest[key]) != string(value) {
			t.Errorf("%s = %s, want %s", key, plan.DurableRest[key], value)
		}
	}
}
