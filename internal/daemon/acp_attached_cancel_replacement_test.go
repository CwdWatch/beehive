package daemon

import (
	"encoding/json"
	"net"
	"testing"
	"time"
)

func TestAttachedCancelledPromptAfterSavedSessionReplacement(t *testing.T) {
	client, server := net.Pipe()
	link := newAttachedDaemonLink(client)
	defer link.Close()
	defer server.Close()
	state := NewAcpDaemonState(AcpDaemonBinding{ActiveSessionID: "replacement"})
	producer := NewAcpUpdateProducer("saved", make(AcpFrameSink, 16))
	producer.CommitSessionNewResponse()
	state.Session = &AcpHostedSession{AcpSessionID: "saved", DaemonActiveSessionID: "replacement", Producer: producer}
	backend := &attachedAcpBackend{link: link, state: state}
	promptReceived := make(chan struct{})
	serverDone := make(chan error, 1)
	go func() {
		dec, enc := json.NewDecoder(server), json.NewEncoder(server)
		var promptID string
		for {
			var frame struct {
				ID      string         `json:"id"`
				Command map[string]any `json:"command"`
			}
			if err := dec.Decode(&frame); err != nil {
				serverDone <- err
				return
			}
			if frame.Command["activeSessionId"] != "replacement" {
				serverDone <- &testAttachedError{}
				return
			}
			typ := frame.Command["type"]
			if typ == "prompt_and_wait" {
				promptID = frame.ID
				close(promptReceived)
				continue
			}
			if typ == "abort_and_clear_queue" {
				if err := enc.Encode(map[string]any{"type": "response", "id": promptID, "success": false, "error": "prompt admission cancelled"}); err != nil {
					serverDone <- err
					return
				}
			}
			data := map[string]any{}
			if typ == "acquire_session_input_pause" {
				data["pauseId"] = "pause"
			}
			if typ == "get_rlm_children" {
				data["children"] = []any{}
			}
			if err := enc.Encode(map[string]any{"type": "response", "id": frame.ID, "success": true, "data": data}); err != nil {
				serverDone <- err
				return
			}
			if typ == "release_session_input_pause" {
				serverDone <- nil
				return
			}
		}
	}()
	reply := make(chan map[string]any, 1)
	go func() {
		reply <- AcpRunPrompt(1, map[string]any{"sessionId": "saved", "prompt": []any{map[string]any{"type": "text", "text": "hello"}}}, "admission", state, backend)
	}()
	select {
	case <-promptReceived:
	case <-time.After(3 * time.Second):
		t.Fatal("prompt not received")
	}
	cancel := AcpArmCancel(state, "saved")
	if cancel.Order != AcpCancelArmed {
		t.Fatalf("cancel = %#v", cancel)
	}
	if err := AcpRunCancelStop(state, backend, "saved", cancel.AdmissionID); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-reply:
		result, _ := got["result"].(map[string]any)
		if result["stopReason"] != "cancelled" {
			t.Fatalf("reply = %#v, want cancelled", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("prompt did not return")
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}

type testAttachedError struct{}

func (*testAttachedError) Error() string { return "command targeted wrong session" }
