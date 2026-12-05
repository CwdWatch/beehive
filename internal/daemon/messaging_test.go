package daemon

import (
	"reflect"
	"testing"
)

func TestLedgerEdgeMatchesDurableSelectors(t *testing.T) {
	edge := LedgerChildEdge{Name: "worker", ChildID: "child-7", Child: "/sessions/session-12.jsonl"}
	for _, selector := range []string{"worker", "child-7", "session-12"} {
		if !LedgerEdgeMatches(edge, selector) {
			t.Errorf("selector %q did not match child edge", selector)
		}
	}
	if LedgerEdgeMatches(edge, "other") {
		t.Fatal("unrelated selector matched child edge")
	}
}

func TestSenderEndpointFromSummaryPreservesFamilyIdentity(t *testing.T) {
	got := SenderEndpointFromSummary(map[string]any{
		"activeSessionId":       "active-child",
		"sessionId":             "durable-child",
		"runtimeKind":           "subagent",
		"sessionName":           "worker",
		"parentActiveSessionId": "active-parent",
		"parentSessionId":       "durable-parent",
		"parentSessionPath":     "/sessions/parent.jsonl",
	}, "cli-1")
	want := map[string]any{
		"activeSessionId":       "active-child",
		"sessionId":             "durable-child",
		"runtimeKind":           "subagent",
		"clientId":              "cli-1",
		"sessionName":           "worker",
		"parentActiveSessionId": "active-parent",
		"parentSessionId":       "durable-parent",
		"parentSessionPath":     "/sessions/parent.jsonl",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sender endpoint mismatch:\n got: %#v\nwant: %#v", got, want)
	}
}
