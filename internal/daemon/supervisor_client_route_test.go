package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestForwardSteerPreservesWorkerReplyAndCanonicalPayload(t *testing.T) {
	worker := NewResidentWorker("worker", WorkerDescriptor{Lifecycle: "ready", RootActiveSessionID: "worker"}, "")
	registry := NewSessionRegistry()
	registry.Insert(worker)
	supervisor := &Supervisor{registry: registry, subscribers: NewSessionSubscribers()}
	epoch := worker.BeginConnection()
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	t.Cleanup(func() { supervisor.NoteWorkerConnectionLost(context.Background(), worker, epoch) })
	if err := supervisor.InstallAuthenticatedWorkerConnection(context.Background(), worker, epoch, server, types.NewPrivateFrameReader(server, types.DefaultPrivateFrameLimits), false); err != nil {
		t.Fatal(err)
	}
	worker.Transition(SessionCreated)
	result := make(chan error, 1)
	go func() {
		defer client.Close()
		frame, ok, err := types.NewPrivateFrameReader(client, types.DefaultPrivateFrameLimits).ReadFrame()
		if err != nil || !ok {
			result <- fmt.Errorf("read frame: %v", err)
			return
		}
		const want = `{"type":"steer","activeSessionId":"worker","message":"hello","content":{"z":1,"a":2},"queueKey":"q","future":{"z":1,"a":2},"clientId":"client"}`
		if string(frame.Payload) != want {
			result <- fmt.Errorf("payload = %s, want %s", frame.Payload, want)
			return
		}
		var header struct {
			RequestID   string `json:"requestId"`
			CommandType string `json:"commandType"`
		}
		if err := json.Unmarshal(frame.Header, &header); err != nil {
			result <- err
			return
		}
		if header.CommandType != "steer" {
			result <- fmt.Errorf("command type = %q", header.CommandType)
			return
		}
		responseHeader, _ := json.Marshal(map[string]any{"outboundType": "response", "requestId": header.RequestID, "ok": true})
		responsePayload := []byte(`{"type":"response","command":"steer","success":true,"data":{"z":1,"a":2}}`)
		encoded, err := types.EncodePrivateFrame(responseHeader, responsePayload, types.DefaultPrivateFrameLimits)
		if err == nil {
			_, err = client.Write(encoded)
		}
		result <- err
	}()
	connection := &clientConnection{clientID: "client", attached: &ClientSubscriptions{}, pause: &ClientConnectionState{}}
	reply := supervisor.DispatchClientCommand(context.Background(), connection, `{"type":"command","id":"request","protocol":{"name":"beehive.daemon","version":7},"command":{"future":{"z":1,"a":2},"queueKey":"q","message":"hello","content":{"z":1,"a":2},"activeSessionId":"worker","type":"steer"}}`)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	const wantReply = `{"id":"request","type":"response","command":"steer","success":true,"data":{"z":1,"a":2}}` + "\n"
	if len(reply.Frames) != 1 || string(reply.Frames[0]) != wantReply {
		t.Fatalf("reply = %q, want %q", reply.Frames, wantReply)
	}
}
