package daemon

import (
	"context"
	"encoding/json"
	"testing"
)

func TestKernelBashTailRejectsNullLines(t *testing.T) {
	engine := &workerKernelBashEngineFake{}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	worker.Core.Created = true
	response := worker.HandleKernelBashActivity(context.Background(), "tail_kernel_bash", json.RawMessage(`{"activityId":"a","lines":null}`))
	if response.Success || response.Error == nil || *response.Error != "lines must be between 1 and 200" || engine.calls != 0 {
		t.Fatalf("response = %+v, engine calls = %d", response, engine.calls)
	}
}
