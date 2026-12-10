package daemon

import (
	"encoding/json"
	"testing"
)

func TestSuspendedPromptRequiresStringStreamingBehavior(t *testing.T) {
	for _, tt := range []struct {
		name     string
		payload  string
		admitted bool
	}{
		{"omitted", `{"message":"next"}`, false},
		{"null", `{"message":"next","streamingBehavior":null}`, false},
		{"number", `{"message":"next","streamingBehavior":1}`, false},
		{"steer", `{"message":"next","streamingBehavior":"steer"}`, true},
		{"empty string", `{"message":"next","streamingBehavior":""}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
			setCreatedForTest(worker)
			worker.Core.QueuedInputSuspended = true
			response := worker.HandlePrompt(json.RawMessage(tt.payload), false)
			if response.Success != tt.admitted || worker.Core.QueuedInputSuspended == tt.admitted || (len(worker.Core.steeringItems()) == 1) != tt.admitted {
				t.Fatalf("response=%+v suspended=%v queued=%d", response, worker.Core.QueuedInputSuspended, len(worker.Core.steeringItems()))
			}
		})
	}
}
