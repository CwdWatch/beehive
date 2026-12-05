package daemon

import (
	"encoding/json"
	"testing"
)

func TestLiveSessionStageLeavesOrdinaryPromptToGenericRouter(t *testing.T) {
	request := clientCommandContext{
		envelope: ParsedDaemonCommand{ID: "prompt-1", Type: "prompt"},
		command:  DaemonCommand{Type: "prompt", Payload: json.RawMessage(`{"activeSessionId":"session-1"}`)},
	}
	result, handled := (&Supervisor{}).executeLiveSessionClientCommand(request)
	if handled || len(result.Frames) != 0 {
		t.Fatalf("ordinary prompt was consumed by live-session stage: handled=%v result=%+v", handled, result)
	}
}

func TestClientPromptAdmissionOnlyReadsPromptInput(t *testing.T) {
	cases := []struct {
		name, commandType, payload, wantID string
		want                               bool
	}{
		{name: "prompt", commandType: "prompt", payload: `{"admissionId":"a1"}`, wantID: "a1", want: true},
		{name: "prompt_and_wait", commandType: "prompt_and_wait", payload: `{"admissionId":"a2"}`, wantID: "a2", want: true},
		{name: "other command", commandType: "steer", payload: `{"admissionId":"a3"}`},
		{name: "null admission", commandType: "prompt", payload: `{"admissionId": null }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, ok := clientPromptAdmission(tc.commandType, json.RawMessage(tc.payload))
			if id != tc.wantID || ok != tc.want {
				t.Fatalf("clientPromptAdmission(%q, %s) = (%q, %v), want (%q, %v)", tc.commandType, tc.payload, id, ok, tc.wantID, tc.want)
			}
		})
	}
}

func TestCancelWaitingPromptAdmissionBeforeWorkerRoute(t *testing.T) {
	connection := &clientConnection{pause: NewClientConnectionState()}
	if err := connection.pause.PromptAdmissions.Register("session-1", "admission-1"); err != nil {
		t.Fatal(err)
	}
	request := clientCommandContext{
		envelope: ParsedDaemonCommand{ID: "cancel-1", Type: "cancel_prompt_admission"},
		command: DaemonCommand{
			Type:    "cancel_prompt_admission",
			Payload: json.RawMessage(`{"activeSessionId":"session-1","admissionId":"admission-1"}`),
		},
		connection: connection,
	}
	result := (&Supervisor{}).cancelLivePromptAdmission(request)
	if len(result.Frames) != 1 {
		t.Fatalf("expected one cancellation response, got %d frames", len(result.Frames))
	}
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success || response.Data.Status != "cancelled" {
		t.Fatalf("waiting admission cancellation = %+v, want success/cancelled", response)
	}
	admission, ok := connection.pause.PromptAdmissions.Status("session-1", "admission-1")
	if !ok || admission.Status != AdmissionCancelled {
		t.Fatalf("admission after cancellation = %+v, %v", admission, ok)
	}
}
