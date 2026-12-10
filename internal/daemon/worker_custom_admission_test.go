package daemon

import (
	"encoding/json"
	"testing"
)

func TestCustomMessageCanonicalizedAtAdmission(t *testing.T) {
	payload := json.RawMessage(`{"message":"fixture","customMessage":{"role":"custom","customType":"fixture","details":{"n":1.00,"n":2.00}}}`)
	for _, command := range []string{"prompt", "steer", "follow_up"} {
		t.Run(command, func(t *testing.T) {
			worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
			setCreatedForTest(worker)
			var response DaemonResponse
			switch command {
			case "prompt":
				response = worker.HandlePrompt(payload, false)
			case "steer":
				response = worker.HandleQueue(payload, LaneSteering)
			case "follow_up":
				response = worker.HandleQueue(payload, LaneFollowUp)
			}
			if !response.Success {
				t.Fatal(response)
			}
			items := worker.Core.steeringItems()
			if command == "follow_up" {
				items = worker.Core.followUpItems()
			}
			want := `{"role":"custom","customType":"fixture","details":{"n":2.0}}`
			if got := string(items[0].CustomMessage); got != want {
				t.Fatalf("custom message = %s, want %s", got, want)
			}
		})
	}
}
