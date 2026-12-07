package daemon

import (
	"encoding/json"
	"testing"
)

func TestWorkflowRunsCoalesceOnlyWhileActive(t *testing.T) {
	registry := NewWorkflowRunRegistry()
	input := json.RawMessage(`{"scope":"local"}`)
	first, duplicate := registry.Begin("g", "repair", input)
	if duplicate {
		t.Fatal("first run marked duplicate")
	}
	same, duplicate := registry.Begin("g", "repair", input)
	if !duplicate || same != first {
		t.Fatal("active duplicate did not coalesce")
	}
	registry.MarkRunning(first)
	status, _ := registry.Status(first)
	var value map[string]any
	_ = json.Unmarshal(status, &value)
	if value["state"] != "running" {
		t.Fatalf("status %s", status)
	}
	registry.Finish(first, json.RawMessage(`{"fixed":true}`), nil)
	next, duplicate := registry.Begin("g", "repair", input)
	if duplicate || next == first {
		t.Fatal("completed run incorrectly coalesced")
	}
}

func TestWorkflowRunStatusWireOrder(t *testing.T) {
	host := NewSupervisorChildSessions(nil, "", "", "")
	host.init()
	worker := &Worker{Engine: &AgentSessionEngine{children: host}}
	id, _ := host.workflows.Begin("g", "repair", json.RawMessage(`{}`))
	payload, _ := json.Marshal(map[string]string{"runId": id})
	check := func(want string) {
		t.Helper()
		response := worker.HandleWorkflowRunStatus(payload)
		got, err := json.Marshal(response.Data)
		if err != nil || string(got) != want {
			t.Fatalf("status = %s, want %s (error %v)", got, want, err)
		}
	}
	prefix := `{"runId":"` + id + `","workflow":"repair","state":"`
	check(prefix + `queued"}`)
	host.workflows.Finish(id, json.RawMessage(`{"z":{"b":2,"a":1},"a":null}`), nil)
	check(prefix + `completed","output":{"z":{"b":2,"a":1},"a":null}}`)
	nullID, _ := host.workflows.Begin("g", "repair", json.RawMessage(`{}`))
	host.workflows.Finish(nullID, json.RawMessage(`null`), nil)
	payload, _ = json.Marshal(map[string]string{"runId": nullID})
	check(`{"runId":"` + nullID + `","workflow":"repair","state":"completed","output":null}`)
}

func TestWorkflowRunStatusPreservesOutputNumbers(t *testing.T) {
	host := NewSupervisorChildSessions(nil, "", "", "")
	host.init()
	worker := &Worker{Engine: &AgentSessionEngine{children: host}}
	id, _ := host.workflows.Begin("g", "repair", json.RawMessage(`{}`))
	host.workflows.Finish(id, json.RawMessage(`{"count":9007199254740993}`), nil)
	payload, err := json.Marshal(map[string]string{"runId": id})
	if err != nil {
		t.Fatal(err)
	}
	response := worker.HandleWorkflowRunStatus(payload)
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Data struct {
			Output struct {
				Count json.Number `json:"count"`
			} `json:"output"`
		} `json:"data"`
	}
	if err := json.Unmarshal(encoded, &got); err != nil || got.Data.Output.Count != "9007199254740993" {
		t.Fatalf("status response = %s, err = %v", encoded, err)
	}
}

func TestWorkflowRunsPreserveObjectOrderForActiveDeduplication(t *testing.T) {
	registry := NewWorkflowRunRegistry()
	first, duplicate := registry.Begin("g", "repair", json.RawMessage(`{"outer":[{"b":2, "a":1}]}`))
	if duplicate {
		t.Fatal("first run marked duplicate")
	}
	same, duplicate := registry.Begin("g", "repair", json.RawMessage(`{ "outer" : [{"b":2,"a":1}] }`))
	if !duplicate || same != first {
		t.Fatal("same ordered JSON did not coalesce")
	}
	if _, duplicate := registry.Begin("g", "repair", json.RawMessage(`{"outer":[{"a":1,"b":2}]}`)); duplicate {
		t.Fatal("different object order incorrectly coalesced")
	}
}

func TestWorkflowRunsCanonicalizeFloatSpellingsWithoutLosingIntegers(t *testing.T) {
	registry := NewWorkflowRunRegistry()
	first, _ := registry.Begin("g", "repair", json.RawMessage(`{"nested":[1.0]}`))
	same, duplicate := registry.Begin("g", "repair", json.RawMessage(`{"nested":[1e0]}`))
	if !duplicate || same != first {
		t.Fatal("equivalent float spellings did not coalesce")
	}
	if _, duplicate := registry.Begin("g", "repair", json.RawMessage(`{"nested":[1]}`)); duplicate {
		t.Fatal("integer and float incorrectly coalesced")
	}
	registry.Begin("g", "repair", json.RawMessage(`9007199254740992`))
	if _, duplicate := registry.Begin("g", "repair", json.RawMessage(`9007199254740993`)); duplicate {
		t.Fatal("distinct large integers incorrectly coalesced")
	}
}
