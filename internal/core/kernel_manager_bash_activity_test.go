package core

import (
	"encoding/json"
	"testing"
)

func TestBashActivityFailureReason(t *testing.T) {
	for _, tc := range []struct{ name, response, want string }{
		{"empty", `{"status":"error","reason":""}`, ""},
		{"message", `{"status":"error","reason":"failed"}`, "failed"},
		{"missing", `{"status":"error"}`, "Kernel bash activity failed"},
		{"null", `{"status":"error","reason":null}`, "Kernel bash activity failed"},
		{"non-string", `{"status":"error","reason":42}`, "Kernel bash activity failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewReplKernelManager(KernelManagerOptions{})
			m.inner.guarded.lifecycle.transition(lifecycleRunningValue())
			m.inner.writeProtocolFrame = func(frame json.RawMessage) error {
				var request struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(frame, &request); err != nil {
					return err
				}
				m.inner.handleDone(request.ID, json.RawMessage(tc.response))
				return nil
			}
			_, err := m.bashActivity("list", nil, 0)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
