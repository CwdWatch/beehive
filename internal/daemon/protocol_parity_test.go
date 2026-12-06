package daemon

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestProtocolReplayInfoAndResponseWireParity(t *testing.T) {
	gen := "g"
	seq := uint64(3)
	resume := types.DaemonResumeCursor{Generation: &gen, Sequence: &seq}
	info := CreateDaemonReplayInfo(&resume, 3, "g")
	if info.Status != types.DaemonReplayStatusComplete || info.FromCursor == nil || info.FromCursor.Sequence != 3 || info.ToCursor == nil {
		t.Fatalf("replay=%#v", info)
	}
	info = CreateDaemonReplayInfo(&resume, 4, "next")
	if info.Status != types.DaemonReplayStatusUnavailable || info.Reason == nil || *info.Reason != "event_generation_changed" {
		t.Fatalf("replay=%#v", info)
	}
	id := "k1"
	response := ResponseSuccess(&id, "compact", map[string]any{"x": 1})
	want := `{"id":"k1","type":"response","command":"compact","success":true,"data":{"x":1}}`
	if got := string(ResponseLineBytes(response)); got != want {
		t.Fatalf("response=%s want=%s", got, want)
	}
	var decoded map[string]any
	if err := json.Unmarshal(ResponseLineBytes(response), &decoded); err != nil || decoded["type"] != "response" {
		t.Fatalf("decoded=%v err=%v", decoded, err)
	}
	if lineData := ResponseLine(response)["data"]; lineData == nil || lineData.(map[string]any)["x"] != float64(1) {
		t.Fatalf("response line data=%#v", lineData)
	}
}

func TestProtocolParsersPreserveRustEnvelopeRules(t *testing.T) {
	line := `{"type":"command","id":"","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"list"}}`
	parsed, err := ParseDaemonCommandLine(line)
	if err != nil || parsed.ID != "" {
		t.Fatalf("parsed=%#v err=%v", parsed, err)
	}
	if _, err := ParseDaemonCommandLine(`{"type":"command","id":null,"protocol":{"name":"beehive.daemon","version":7},"command":{"type":"list"}}`); err == nil || err.Error() != "Invalid daemon command: command envelope is missing id" {
		t.Fatalf("null envelope ID: %v", err)
	}
	if _, err := ParseSupervisorCommandLine(`{"type":"list"}`); err == nil || err.Error() != "Daemon commands require protocol 7 or newer" {
		t.Fatalf("error=%v", err)
	}
	if _, err := ParseDaemonCommandLine(`{"type":"command","id":"c","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"prompt"}}`); err == nil || err.Error() != "Invalid daemon command: malformed prompt command" {
		t.Fatalf("error=%v", err)
	}
}

func TestCommandSelectorAndUnknownSessionParity(t *testing.T) {
	command := types.DaemonCommand{Type: "prompt", Raw: json.RawMessage(`{"type":"prompt","activeSessionId":"s"}`)}
	if got := CommandActiveSessionID(command); got == nil || *got != "s" || CommandTypeName(command) != "prompt" {
		t.Fatalf("selector=%v type=%q", got, CommandTypeName(command))
	}
	message := UnknownActiveSession("session-x")
	if message != "Unknown active session: session-x" || !IsUnknownActiveSession(message) {
		t.Fatalf("message=%q", message)
	}
}
