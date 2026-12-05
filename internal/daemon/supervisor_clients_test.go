package daemon

import (
	"encoding/json"
	"testing"
)

func TestClientCommandPayloadFlattensCreateConfigInOrder(t *testing.T) {
	command := json.RawMessage(`{"command":{"type":"create","id":"s","config":{"model":"m","cwd":"/work"}}}`)
	kind, payload, err := ClientCommandPayload(command, "client")
	if err != nil {
		t.Fatal(err)
	}
	if kind != "create" {
		t.Fatalf("kind = %q", kind)
	}
	want := `{"type":"create","id":"s","clientId":"client","model":"m","cwd":"/work"}`
	if string(payload) != want {
		t.Fatalf("payload = %s, want %s", payload, want)
	}
}

func TestClientAttachPayloadSeparatesClientAndWorkerCapabilities(t *testing.T) {
	command := json.RawMessage(`{"type":"attach","activeSessionId":"a","capabilities":["chunked_snapshot","unknown","event_sequence"]}`)
	kind, payload, err := ClientCommandPayload(command, "client")
	if err != nil {
		t.Fatal(err)
	}
	if kind != "attach" {
		t.Fatalf("kind = %q", kind)
	}
	want := `{"type":"attach","activeSessionId":"a","capabilities":["attach_snapshot","event_sequence","slim_attach"],"clientId":"client","clientCapabilities":["chunked_snapshot","event_sequence"]}`
	if string(payload) != want {
		t.Fatalf("payload = %s, want %s", payload, want)
	}
}

func TestClientCommandDomainAndSelectorPresence(t *testing.T) {
	cases := []struct {
		command      string
		wantDomain   string
		wantSelector bool
	}{
		{`{"type":"delete_saved_session"}`, "saved-session", false},
		{`{"type":"delete_saved_session","activeSessionId":""}`, "worker-route", true},
		{`{"type":"shutdown"}`, "daemon", false},
		{`{"type":"cron_add"}`, "schedule", false},
	}
	for _, tc := range cases {
		command := json.RawMessage(tc.command)
		if got := ClientCommandDomain(command); got != tc.wantDomain {
			t.Errorf("ClientCommandDomain(%s) = %q, want %q", command, got, tc.wantDomain)
		}
		_, gotSelector := ClientActiveSessionSelector(command)
		if gotSelector != tc.wantSelector {
			t.Errorf("selector presence for %s = %t, want %t", command, gotSelector, tc.wantSelector)
		}
	}
}

func TestClientResponseSpliceableRequiresTypedPathForBookkeeping(t *testing.T) {
	response := json.RawMessage(`{"type":"response","success":true,"activeSessionId":"a"}`)
	if !ClientResponseSpliceable(json.RawMessage(`{"type":"prompt"}`), response, false) {
		t.Fatal("plain worker response should be spliceable")
	}
	if ClientResponseSpliceable(json.RawMessage(`{"type":"detach"}`), response, false) {
		t.Fatal("detach response requires supervisor bookkeeping")
	}
	if ClientResponseSpliceable(json.RawMessage(`{"type":"attach","capabilities":["chunked_snapshot"]}`), response, false) {
		t.Fatal("chunked attach response requires typed handling")
	}
	if ClientResponseSpliceable(json.RawMessage(`{"type":"attach"}`), json.RawMessage(`{"type":"response","success":true}`), false) {
		t.Fatal("attach without active-session hint must not be relayed raw")
	}
}

func TestRlmDeleteReasonWireValues(t *testing.T) {
	for _, reason := range []string{"user", "parent-teardown", "revoked", "gc"} {
		if !validRlmDeleteReason(reason) {
			t.Errorf("valid delete reason %q was rejected", reason)
		}
	}
	if validRlmDeleteReason("unknown") {
		t.Fatal("unknown delete reason was accepted")
	}
}

func TestClientAttachPayloadDefaultsCapabilitiesWhenAbsentOrNull(t *testing.T) {
	for _, command := range []string{`{"type":"attach"}`, `{"type":"attach","capabilities":null}`} {
		_, payload, err := ClientCommandPayload(json.RawMessage(command), "client")
		if err != nil {
			t.Fatal(err)
		}
		want := `{"type":"attach","clientId":"client","capabilities":["attach_snapshot","event_sequence","slim_attach"],"clientCapabilities":["attach_snapshot","event_sequence"]}`
		if string(payload) != want {
			t.Errorf("payload for %s = %s, want %s", command, payload, want)
		}
	}
}
