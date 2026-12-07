package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestLiveSummaryStillChecksSessionName(t *testing.T) {
	s := &Supervisor{registry: NewSessionRegistry()}
	worker := NewResidentWorker("worker", WorkerDescriptor{WorkerID: "worker"}, "")
	worker.commandChannel = newWorkerRequestQueue(1)
	s.registry.Insert(worker)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.AssertSessionNameAvailable(ctx, "agent") }()
	request, err := worker.commandChannel.receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	worker.ResolvePending(request.RequestID, WorkerReply{Relayed: &WorkerRelay{Payload: []byte(`{"type":"get_state","success":true,"data":{"sessionName":"agent","z":2,"a":1}}`)}})
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "unavailable") {
			t.Fatalf("name was not rejected: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("name check did not finish")
	}
}

func TestLiveListPreservesWorkerSummaryWire(t *testing.T) {
	s := &Supervisor{registry: NewSessionRegistry()}
	worker := NewResidentWorker("worker", WorkerDescriptor{WorkerID: "worker"}, "")
	worker.commandChannel = newWorkerRequestQueue(1)
	s.registry.Insert(worker)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan DaemonResponse, 1)
	go func() { done <- s.HandleList(ctx, "cmd", "list", nil, nil, nil) }()
	request, err := worker.commandChannel.receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	worker.ResolvePending(request.RequestID, WorkerReply{Relayed: &WorkerRelay{Payload: []byte(`{"type":"get_state","success":true,"data":{"sessionName":"agent","z":9007199254740993,"a":{"z":2,"a":1}}}`)}})
	select {
	case response := <-done:
		encoded, err := json.Marshal(response)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(encoded), `{"sessionName":"agent","z":9007199254740993,"a":{"z":2,"a":1}}`) {
			t.Fatalf("summary wire changed: %s", encoded)
		}
		var decoded struct {
			Data struct {
				Sessions []struct {
					SessionName string `json:"sessionName"`
				} `json:"sessions"`
			} `json:"data"`
		}
		if err := json.Unmarshal(encoded, &decoded); err != nil || len(decoded.Data.Sessions) != 1 || decoded.Data.Sessions[0].SessionName != "agent" {
			t.Fatalf("consumer decode: %+v, %v", decoded, err)
		}
	case <-ctx.Done():
		t.Fatal("list did not finish")
	}
}
