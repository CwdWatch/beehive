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

func TestProtocolAdmissionMatrix(t *testing.T) {
	supervisor := &Supervisor{}
	supervisor.shuttingDown.Store(true)
	for _, tc := range []struct {
		protocol string
		accepted bool
	}{
		{`{"name":"beehive.daemon","version":7}`, true},
		{`{"name":"beehive.daemon","version":6}`, false},
		{`{"name":"beehive.daemon","version":8}`, false},
		{`{"name":"wrong","version":7}`, false},
		{`{"name":"beehive.daemon","version":7.0}`, false},
		{`null`, false},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			line := fmt.Sprintf(`{"type":"command","id":"r","protocol":%s,"command":{"type":"list"}}`, tc.protocol)
			result := supervisor.DispatchClientCommand(context.Background(), &clientConnection{id: "test"}, line)
			if len(result.Frames) != 1 {
				t.Fatalf("frames: %q", result.Frames)
			}
			var reply struct {
				Command string `json:"command"`
			}
			if err := json.Unmarshal(result.Frames[0], &reply); err != nil {
				t.Fatal(err)
			}
			if (reply.Command != "parse") != tc.accepted {
				t.Fatalf("response: %s", result.Frames[0])
			}
		})
	}
}

func TestWorkerAdmissionIgnoresProtocolVersionButRetainsIdentity(t *testing.T) {
	for _, tc := range []struct {
		version, token string
		accepted       bool
	}{
		{`7`, "secret", true}, {`6`, "secret", true}, {`8`, "secret", true}, {`null`, "secret", true}, {`7`, "wrong", false},
	} {
		t.Run(tc.version+tc.token, func(t *testing.T) {
			w := NewWorker(WorkerConfig{Token: "secret", WorkerInstanceID: "w"}, nil)
			server, client := net.Pipe()
			done := make(chan error, 1)
			go func() { done <- w.HandleWorkerConnection(context.Background(), server) }()
			defer client.Close()
			if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := readWorkerFrame(client); err != nil {
				t.Fatal(err)
			}
			header := []byte(`{"kind":"command","requestId":"r","commandType":"worker_auth"}`)
			payload := []byte(fmt.Sprintf(`{"token":%q,"supervisorGeneration":"g","supervisorPid":123,"supervisorSocketPath":"/dev/shm/s","workerInstanceId":"w","protocol":{"name":"beehive.daemon","version":%s}}`, tc.token, tc.version))
			if err := types.WriteFrame(client, header, payload, types.DefaultPrivateFrameLimits); err != nil {
				t.Fatal(err)
			}
			frame, err := readWorkerFrame(client)
			if err != nil {
				t.Fatal(err)
			}
			var response struct {
				Success bool `json:"success"`
			}
			if err := json.Unmarshal(frame.Payload, &response); err != nil {
				t.Fatal(err)
			}
			if response.Success != tc.accepted {
				t.Fatalf("response: %s", frame.Payload)
			}
			client.Close()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
