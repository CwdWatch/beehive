package core

import (
	"encoding/json"
	"testing"
)

func TestFactoryActivitySettlesKernelReply(t *testing.T) {
	for _, tc := range []struct{ name, response, want, wantErr string }{
		{"result", `{"event":"done","id":"request","status":"ok","result":{"run_id":"r","state":"running"}}`, `{"run_id":"r","state":"running"}`, ""},
		{"failure", `{"status":"error","reason":"unknown run"}`, "", "unknown run"},
		{"missing result", `{"status":"ok"}`, "", "Kernel factory activity reply carried no result"},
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
			got, err := m.factoryActivity("graph", nil, nil, nil)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
			} else if err != nil || string(got) != tc.want {
				t.Fatalf("result = %s, error = %v; want %s", got, err, tc.want)
			}
		})
	}
}
