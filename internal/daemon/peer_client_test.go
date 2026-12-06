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

func TestPeerSocketDeliveryTransportRoundTripsPeerDelivery(t *testing.T) {
	client, server := net.Pipe()
	transport := &peerSocketDeliveryTransport{conn: client, reader: types.NewPrivateFrameReader(client, types.DefaultPrivateFrameLimits)}
	defer transport.Close()
	serverReader := types.NewPrivateFrameReader(server, types.DefaultPrivateFrameLimits)
	serverDone := make(chan error, 1)
	go func() {
		defer server.Close()
		helloHeader, _ := json.Marshal(map[string]any{"kind": "outbound", "outboundType": "daemon_hello"})
		if err := types.WriteFrame(server, helloHeader, []byte(`{"type":"daemon_hello"}`), types.DefaultPrivateFrameLimits); err != nil {
			serverDone <- err
			return
		}
		for _, command := range []string{"peer_auth", "worker_deliver_message"} {
			frame, ok, err := serverReader.ReadFrame()
			if err != nil || !ok {
				serverDone <- fmt.Errorf("read %s: ok=%t err=%v", command, ok, err)
				return
			}
			var routing struct {
				RequestID   string `json:"requestId"`
				CommandType string `json:"commandType"`
			}
			var payload map[string]any
			if json.Unmarshal(frame.Header, &routing) != nil || routing.CommandType != command || json.Unmarshal(frame.Payload, &payload) != nil {
				serverDone <- fmt.Errorf("invalid %s request", command)
				return
			}
			if command == "peer_auth" && (payload["grantId"] != "grant" || payload["purpose"] != PeerPurposeWorker) {
				serverDone <- fmt.Errorf("invalid peer_auth payload: %#v", payload)
				return
			}
			if command == "worker_deliver_message" && (payload["targetActiveSessionId"] != "target" || payload["message"] != "hello" || payload["priority"] != "high" || payload["deliveryMode"] != "steer") {
				serverDone <- fmt.Errorf("invalid delivery payload: %#v", payload)
				return
			}
			response, _ := json.Marshal(workerPrivateResponse{Command: command, Success: true, Data: map[string]any{"accepted": true}})
			responseHeader, _ := json.Marshal(map[string]any{"kind": "outbound", "outboundType": "response", "requestId": routing.RequestID})
			if err := types.WriteFrame(server, responseHeader, response, types.DefaultPrivateFrameLimits); err != nil {
				serverDone <- err
				return
			}
		}
		serverDone <- nil
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ticket := PeerTransportTicket{GrantID: "grant", Token: "secret", WorkerInstanceID: "worker", ActiveSessionID: "target"}
	if err := transport.Hello(ctx); err != nil {
		t.Fatal(err)
	}
	if err := transport.Authenticate(ctx, ticket); err != nil {
		t.Fatal(err)
	}
	response, err := transport.Deliver(ctx, ticket, "hello", map[string]any{"clientId": "agent"}, "steer", "high")
	if err != nil {
		t.Fatal(err)
	}
	got, ok := response.(DaemonResponse)
	if !ok || !got.Success || got.Type != "worker_deliver_message" {
		t.Fatalf("response = %#v", response)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}
