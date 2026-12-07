package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestWorkerSummaryRecoveringWireOrder(t *testing.T) {
	s := &Supervisor{}
	worker := NewResidentWorker("worker-1", WorkerDescriptor{WorkerID: "worker-1"}, "")
	worker.commandChannel = newWorkerRequestQueue(1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan any, 1)
	go func() { result <- s.workerSummary(ctx, worker) }()
	request, err := worker.commandChannel.receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	worker.ResolvePending(request.RequestID, WorkerReply{Typed: &DaemonResponse{Success: false}})
	var summary any
	select {
	case summary = <-result:
	case <-ctx.Done():
		t.Fatal("summary did not finish")
	}
	got, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"worker-1","lifecycle":"recovering","activity":"idle","isSessionActive":false,"sessionId":"","cwd":"","isStreaming":false,"isCompacting":false,"attachedClients":0,"messageCount":0,"sessionActions":{"queuedCount":0,"steering":[],"followUps":[]}}`
	if string(got) != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}
