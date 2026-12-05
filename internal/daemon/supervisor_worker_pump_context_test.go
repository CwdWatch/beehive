package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestAuthenticatedWorkerPumpsOutliveClientRequestContext(t *testing.T) {
	supervisor := &Supervisor{}
	resident := NewResidentWorker("worker-1", WorkerDescriptor{}, "")
	epoch := resident.BeginConnection()
	clientConn, workerConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = workerConn.Close()
	})
	t.Cleanup(func() {
		supervisor.NoteWorkerConnectionLost(context.Background(), resident, epoch)
	})
	requestCtx, cancel := context.WithCancel(context.Background())
	if err := supervisor.InstallAuthenticatedWorkerConnection(requestCtx, resident, epoch, clientConn, types.NewPrivateFrameReader(clientConn, types.DefaultPrivateFrameLimits), false); err != nil {
		cancel()
		t.Fatal(err)
	}
	resident.Transition(SessionCreated)
	cancel()

	workerResult := make(chan error, 1)
	go func() {
		defer workerConn.Close()
		reader := types.NewPrivateFrameReader(workerConn, types.DefaultPrivateFrameLimits)
		frame, ok, err := reader.ReadFrame()
		if err != nil {
			workerResult <- err
			return
		}
		if !ok {
			workerResult <- errors.New("supervisor closed before sending a request")
			return
		}
		var requestHeader struct {
			RequestID   string `json:"requestId"`
			CommandType string `json:"commandType"`
		}
		if err := json.Unmarshal(frame.Header, &requestHeader); err != nil {
			workerResult <- err
			return
		}
		if requestHeader.CommandType != "get_state" || requestHeader.RequestID == "" {
			workerResult <- fmt.Errorf("unexpected worker request header: %s", frame.Header)
			return
		}
		responseHeader, err := json.Marshal(map[string]any{"outboundType": "response", "requestId": requestHeader.RequestID, "ok": true})
		if err != nil {
			workerResult <- err
			return
		}
		responsePayload, err := json.Marshal(map[string]any{"id": requestHeader.RequestID, "command": "get_state", "success": true, "data": map[string]any{}})
		if err != nil {
			workerResult <- err
			return
		}
		encoded, err := types.EncodePrivateFrame(responseHeader, responsePayload, types.DefaultPrivateFrameLimits)
		if err == nil {
			_, err = workerConn.Write(encoded)
		}
		workerResult <- err
	}()

	reply, err := supervisor.RouteCommandReady(context.Background(), resident, "get_state", json.RawMessage(`{}`), time.Second, SupervisorInternal)
	if err != nil {
		t.Fatalf("RouteCommandReady() after client cancellation = %v", err)
	}
	response, err := reply.TypedResponse()
	if err != nil || !response.Success {
		t.Fatalf("worker response = %+v, err = %v", response, err)
	}
	select {
	case err := <-workerResult:
		if err != nil {
			t.Fatalf("fake worker: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("fake worker did not complete the request")
	}
}
