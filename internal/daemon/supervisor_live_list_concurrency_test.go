package daemon

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestLiveListRequestsWorkersConcurrently(t *testing.T) {
	s := &Supervisor{registry: NewSessionRegistry()}
	workers := make([]*ResidentWorker, 2)
	for i := range workers {
		id := fmt.Sprint(i)
		workers[i] = NewResidentWorker(id, WorkerDescriptor{WorkerID: id}, "")
		workers[i].commandChannel = newWorkerRequestQueue(1)
		s.registry.Insert(workers[i])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan DaemonResponse, 1)
	go func() { result <- s.HandleList(ctx, "cmd", "list", nil, nil, nil) }()
	requests := make([]WorkerRequest, len(workers))
	for i, worker := range workers {
		request, err := worker.commandChannel.receive(ctx)
		if err != nil {
			t.Fatalf("worker %d did not receive a request before replies: %v", i, err)
		}
		requests[i] = request
	}
	for i := len(workers) - 1; i >= 0; i-- {
		workers[i].ResolvePending(requests[i].RequestID, WorkerReply{Typed: &DaemonResponse{Success: true, Data: workers[i].WorkerID}})
	}
	select {
	case response := <-result:
		if !response.Success {
			t.Fatalf("list failed: %+v", response)
		}
		sessions := response.Data.(map[string]any)["sessions"].([]any)
		if len(sessions) != 2 || sessions[0] == sessions[1] {
			t.Fatalf("unexpected sessions: %v", sessions)
		}
	case <-ctx.Done():
		t.Fatal("list did not finish")
	}
}

func TestWorkerSummariesPreserveInputOrder(t *testing.T) {
	s := &Supervisor{}
	workers := make([]*ResidentWorker, 2)
	for i := range workers {
		id := fmt.Sprint(i)
		workers[i] = NewResidentWorker(id, WorkerDescriptor{WorkerID: id}, "")
		workers[i].commandChannel = newWorkerRequestQueue(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan []any, 1)
	go func() { result <- s.workerSummaries(ctx, workers) }()
	requests := make([]WorkerRequest, len(workers))
	for i, worker := range workers {
		request, err := worker.commandChannel.receive(ctx)
		if err != nil {
			t.Fatalf("worker %d request: %v", i, err)
		}
		requests[i] = request
	}
	for i := len(workers) - 1; i >= 0; i-- {
		workers[i].ResolvePending(requests[i].RequestID, WorkerReply{Typed: &DaemonResponse{Success: true, Data: workers[i].WorkerID}})
	}
	select {
	case got := <-result:
		if want := []any{"0", "1"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	case <-ctx.Done():
		t.Fatal("summaries did not finish")
	}
}
