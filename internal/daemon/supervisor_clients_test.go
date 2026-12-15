package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestDispatchRejectsBareSupervisorCommands(t *testing.T) {
	s := &Supervisor{}
	s.shuttingDown.Store(true)
	result := s.DispatchClientCommand(context.Background(), &clientConnection{}, `{"id":"req","type":"list"}`)
	if len(result.Frames) != 1 {
		t.Fatalf("frames = %q", result.Frames)
	}
	var reply struct {
		ID, Command, Error string
	}
	if err := json.Unmarshal(result.Frames[0], &reply); err != nil {
		t.Fatal(err)
	}
	if reply.ID != "req" || reply.Command != "parse" || reply.Error != "Daemon commands require protocol 7 or newer" {
		t.Fatalf("unexpected reply: %s", result.Frames[0])
	}
}

func TestDispatchPreservesExplicitEmptyRequestID(t *testing.T) {
	s := &Supervisor{}
	s.shuttingDown.Store(true)
	connection := &clientConnection{id: "test"}
	for _, tc := range []struct {
		name, line, wantID string
	}{
		{"valid envelope", `{"type":"command","id":"","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"list"}}`, `""`},
		{"invalid command", `{"type":"command","id":"","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"prompt"}}`, `""`},
		{"null ID", `{"type":"command","id":null,"protocol":{"name":"beehive.daemon","version":7},"command":{"type":"list"}}`, ""},
		{"legacy without ID", `{"type":"list"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := s.DispatchClientCommand(context.Background(), connection, tc.line)
			if len(result.Frames) != 1 {
				t.Fatalf("frames = %q", result.Frames)
			}
			var response struct{ ID json.RawMessage }
			if err := json.Unmarshal(result.Frames[0], &response); err != nil || string(response.ID) != tc.wantID {
				t.Fatalf("response = %s, want id %q (decode error: %v)", result.Frames[0], tc.wantID, err)
			}
		})
	}
}

func TestStampClientResponseWrapsPrivateWorkerReply(t *testing.T) {
	const private = `{"command":"detach","success":true}`
	const want = `{"type":"response","command":"detach","success":true,"id":"acp-13"}`
	if got := stampClientResponse(json.RawMessage(private), "acp-13", "detach"); string(got) != want {
		t.Fatalf("response = %s, want %s", got, want)
	}
}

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

func TestExecuteBashAndWaitCommandFieldRemainsPayload(t *testing.T) {
	command := json.RawMessage(`{"type":"execute_bash_and_wait","activeSessionId":"active","command":"printf ok"}`)
	if got := ClientCommandType(command); got != "execute_bash_and_wait" {
		t.Fatalf("command type = %q", got)
	}
	if got := SalvageCommandType(string(command)); got == nil || *got != "execute_bash_and_wait" {
		t.Fatalf("salvaged command type = %v", got)
	}
	if selector, ok := ClientActiveSessionSelector(command); !ok || selector != "active" {
		t.Fatalf("active session selector = %q, present = %t", selector, ok)
	}
	kind, payload, err := ClientCommandPayload(command, "client")
	if err != nil {
		t.Fatal(err)
	}
	if kind != "execute_bash_and_wait" {
		t.Fatalf("worker command type = %q", kind)
	}
	var got struct {
		ActiveSessionID string `json:"activeSessionId"`
		Command         string `json:"command"`
		ClientID        string `json:"clientId"`
	}
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.ActiveSessionID != "active" || got.Command != "printf ok" || got.ClientID != "client" {
		t.Fatalf("worker payload = %+v", got)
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

func TestClientKillIsPlainOnlyOutsideRLMChildClose(t *testing.T) {
	cases := []struct {
		name      string
		command   string
		depth     string
		wantPlain bool
	}{
		{name: "ordinary root kill", command: `{"type":"kill"}`, depth: `2`, wantPlain: true},
		{name: "marked child close", command: `{"type":"kill","rlmCloseReason":"parent-teardown"}`, depth: `1`},
		{name: "root marked close", command: `{"type":"kill","rlmCloseReason":"parent-teardown"}`, depth: `0`, wantPlain: true},
		{name: "missing depth remains root", command: `{"type":"kill","rlmCloseReason":null}`, wantPlain: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			descriptor := WorkerDescriptor{CreateCommand: WorkerCreateCommand{Rest: map[string]json.RawMessage{}}}
			if tc.depth != "" {
				descriptor.CreateCommand.Rest["rlmDepth"] = json.RawMessage(tc.depth)
			}
			if got := ClientKillIsPlain(json.RawMessage(tc.command), descriptor); got != tc.wantPlain {
				t.Fatalf("ClientKillIsPlain() = %t, want %t", got, tc.wantPlain)
			}
		})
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

func TestRoutedSessionNameReservationRejectsBlankNames(t *testing.T) {
	supervisor := &Supervisor{}
	_, err := supervisor.reserveRoutedSessionName(&ResidentWorker{}, "  ")
	if err == nil || err.Error() != "Session name must not be empty" {
		t.Fatalf("blank routed name error = %v", err)
	}
}

func TestRoutedSessionNameReservationFindsSavedSiblingOnDisk(t *testing.T) {
	dir := t.TempDir()
	current := seedTranscript(t, dir, "current", `{"type":"session","id":"current","timestamp":"now","cwd":"/"}`, "")
	seedTranscript(t, dir, "peer", `{"type":"session","id":"peer","timestamp":"now","cwd":"/"}`, `{"type":"session_info","id":"info","timestamp":"now","name":"taken"}`)
	supervisor := &Supervisor{registry: NewSessionRegistry(), roster: NewAgentRoster(), pendingSessionNames: make(map[string]struct{})}
	worker := &ResidentWorker{Descriptor: WorkerDescriptor{WorkerID: "current", SessionFile: current, CreateCommand: WorkerCreateCommand{Rest: map[string]json.RawMessage{}}}}
	if _, err := supervisor.reserveRoutedSessionName(worker, "taken"); err == nil {
		t.Fatal("name used only by a saved sibling was available")
	}
}

func TestRoutedSessionNameReservationDoesNotFoldTranscripts(t *testing.T) {
	dir := t.TempDir()
	current := seedTranscript(t, dir, "current", `{"type":"session","id":"current","timestamp":"now","cwd":"/"}`, `{"type":"session_info","id":"a","timestamp":"now","name":"free"}`)
	seedTranscript(t, dir, "peer", `{"type":"session","id":"peer","timestamp":"now","cwd":"/"}`, `{"type":"session_info","id":"a","timestamp":"now","name":"free"}
{"type":"session_info","id":"b","timestamp":"now","name":" taken "}
{"type":"session_info","id":"c","timestamp":"now","name":"bad","name":"row"}`)
	seedTranscript(t, dir, "child", `{"type":"session","id":"child","timestamp":"now","cwd":"/","parentSession":"peer","rlmDepth":1}`, `{"type":"session_info","id":"a","timestamp":"now","name":"free"}`)
	s := &Supervisor{registry: NewSessionRegistry(), roster: NewAgentRoster(), options: SupervisorOptions{AgentDir: dir}, pendingSessionNames: make(map[string]struct{})}
	worker := &ResidentWorker{WorkerID: "worker", Descriptor: WorkerDescriptor{SessionFile: current}}
	if _, err := s.reserveRoutedSessionName(worker, "taken"); err == nil || err.Error() != NameUnavailableError("taken", 0) || len(s.pendingSessionNames) != 0 {
		t.Fatalf("conflict: err=%v, pending=%v", err, s.pendingSessionNames)
	}
	reservation, err := s.reserveRoutedSessionName(worker, "free")
	if err != nil {
		t.Fatal(err)
	}
	reservation.Release()
	if err := s.assertFamilyNameAvailable(NameScope{ID: current, Name: "free"}); err != nil {
		t.Fatal(err)
	}
	store, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.Database().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM session_info_stats`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("name checks rebuilt %d transcript summaries", count)
	}
}

func TestRoutedSessionNameReservationSerializesSameScope(t *testing.T) {
	supervisor := &Supervisor{registry: NewSessionRegistry(), roster: NewAgentRoster(), pendingSessionNames: make(map[string]struct{})}
	worker := &ResidentWorker{}
	first, err := supervisor.reserveRoutedSessionName(worker, "worker")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.reserveRoutedSessionName(worker, "worker"); err == nil {
		t.Fatal("duplicate in-flight name reservation succeeded")
	}
	first.Release()
	second, err := supervisor.reserveRoutedSessionName(worker, "worker")
	if err != nil {
		t.Fatalf("released name remained reserved: %v", err)
	}
	second.Release()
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
		var gotFields, wantFields map[string]json.RawMessage
		if err := json.Unmarshal(payload, &gotFields); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(want), &wantFields); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(gotFields, wantFields) {
			t.Errorf("payload for %s = %s, want %s", command, payload, want)
		}
	}
}

func TestOwnerCleanupGenerationRejectsReplacedTimers(t *testing.T) {
	worker := &ResidentWorker{}
	firstCanceled := false
	first := worker.SetOwnerCleanup(func() { firstCanceled = true })
	second := worker.SetOwnerCleanup(func() {})
	if first == second {
		t.Fatal("replacing the cleanup timer did not advance its generation")
	}
	if !firstCanceled {
		t.Fatal("replacing the cleanup timer did not cancel the previous timer")
	}
	if worker.FinishOwnerCleanup(first) {
		t.Fatal("stale cleanup timer cleared the replacement")
	}
	if !worker.FinishOwnerCleanup(second) {
		t.Fatal("current cleanup timer could not clear itself")
	}
	if !worker.OwnerCleanupGenerationCurrent(second) {
		t.Fatal("finishing the current timer changed its generation")
	}
	worker.CancelOwnerCleanup()
	if worker.OwnerCleanupGenerationCurrent(second) {
		t.Fatal("cancellation did not invalidate the current generation")
	}
}

func TestMarshalDaemonResponseUsesProtocolEnvelope(t *testing.T) {
	id := "request-1"
	errorMessage := "not available"
	tests := []struct {
		name     string
		response DaemonResponse
		want     map[string]any
	}{
		{
			name: "success",
			response: DaemonResponse{
				Type: "list_saved_sessions", ID: &id, Success: true,
				Data: map[string]any{"sessions": []any{"saved-session"}},
			},
			want: map[string]any{
				"type": "response", "command": "list_saved_sessions", "id": "request-1", "success": true,
				"data": map[string]any{"sessions": []any{"saved-session"}},
			},
		},
		{
			name:     "failure",
			response: DaemonResponse{Type: "roster_subscribe", Success: false, Error: &errorMessage},
			want: map[string]any{
				"type": "response", "command": "roster_subscribe", "success": false, "error": "not available",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got map[string]any
			if err := json.Unmarshal(marshalDaemonResponse(tt.response), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("response = %#v, want %#v", got, tt.want)
			}
		})
	}
}
