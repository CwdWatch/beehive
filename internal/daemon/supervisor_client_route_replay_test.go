package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestReboundReattachPreservesReplayCursor(t *testing.T) {
	id, file := "durable", "/synthetic/session.jsonl"
	s := &Supervisor{registry: NewSessionRegistry(), sessionBindings: newSessionBindingTable(), subscribers: NewSessionSubscribers()}
	s.RecordSessionBinding("old", &id, &file)
	s.RecordSessionBinding("current", &id, &file)
	resident := NewResidentWorker("current", WorkerDescriptor{RootActiveSessionID: "current", RootSessionID: &id, SessionFile: file}, "")
	s.registry.Insert(resident)
	epoch := resident.BeginConnection()
	supervisorConn, workerConn := net.Pipe()
	t.Cleanup(func() {
		_ = supervisorConn.Close()
		_ = workerConn.Close()
		s.NoteWorkerConnectionLost(context.Background(), resident, epoch)
	})
	if err := s.InstallAuthenticatedWorkerConnection(context.Background(), resident, epoch, supervisorConn, types.NewPrivateFrameReader(supervisorConn, types.DefaultPrivateFrameLimits), false); err != nil {
		t.Fatal(err)
	}
	resident.Transition(SessionCreated)
	done := make(chan error, 1)
	go func() {
		reader := types.NewPrivateFrameReader(workerConn, types.DefaultPrivateFrameLimits)
		frame, ok, err := reader.ReadFrame()
		if err != nil {
			done <- err
			return
		}
		if !ok {
			done <- fmt.Errorf("no worker request")
			return
		}
		var h struct {
			RequestID   string `json:"requestId"`
			CommandType string `json:"commandType"`
		}
		if err := json.Unmarshal(frame.Header, &h); err != nil {
			done <- err
			return
		}
		var payload struct {
			Type   string `json:"type"`
			Active string `json:"activeSessionId"`
			Cursor struct {
				Generation string `json:"generation"`
				Sequence   uint64 `json:"sequence"`
			} `json:"resumeCursor"`
		}
		if err := json.Unmarshal(frame.Payload, &payload); err != nil {
			done <- err
			return
		}
		if h.CommandType != "attach" || payload.Type != "attach" || payload.Active != "current" || payload.Cursor.Generation != "old-generation" || payload.Cursor.Sequence != 9007199254740993 {
			done <- fmt.Errorf("unexpected request header=%s payload=%s", frame.Header, frame.Payload)
			return
		}
		header, _ := json.Marshal(map[string]any{"outboundType": "response", "requestId": h.RequestID, "ok": true})
		response := []byte(`{"type":"response","command":"attach","success":true,"data":{"activeSessionId":"current","lastEventSequence":9007199254740993,"lastEventCursor":{"generation":"new-generation","sequence":9007199254740993},"replay":{"status":"unavailable","reason":"generation_mismatch"}}}`)
		encoded, err := types.EncodePrivateFrame(header, response, types.DefaultPrivateFrameLimits)
		if err == nil {
			_, err = workerConn.Write(encoded)
		}
		done <- err
	}()
	attached := NewClientSubscriptions("client", 4)
	attached.Attach(s.subscribers, "old")
	connection := &clientConnection{id: "client", attached: attached}
	command := json.RawMessage(`{"type":"reattach","activeSessionId":"old","resumeCursor":{"generation":"old-generation","sequence":9007199254740993}}`)
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "request", Type: "reattach", Command: command}, command: DaemonCommand{Type: "reattach", Payload: command}, connection: connection, clientID: "client"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	request.ctx = ctx
	result := s.routeClientCommand(request)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(result.Frames) != 1 {
		t.Fatalf("frames = %s", result.Frames)
	}
	var response struct {
		Command string `json:"command"`
		Success bool   `json:"success"`
		Data    struct {
			Sequence uint64 `json:"lastEventSequence"`
			Cursor   struct {
				Generation string `json:"generation"`
				Sequence   uint64 `json:"sequence"`
			} `json:"lastEventCursor"`
			Replay struct {
				Status string `json:"status"`
			} `json:"replay"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success || response.Command != "reattach" || response.Data.Sequence != 9007199254740993 || response.Data.Cursor.Sequence != 9007199254740993 || response.Data.Cursor.Generation != "new-generation" || response.Data.Replay.Status != "unavailable" {
		t.Fatalf("response = %s", result.Frames[0])
	}
	if attached.Contains("old") || !attached.Contains("current") {
		t.Fatalf("subscriptions = %v", attached.SessionIDs())
	}
}
