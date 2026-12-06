package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMCPToolListingDoneMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		want           []json.RawMessage
	}{
		{"connections", `{"status":"ok","connections":[{"server":"a"},"failed"]}`, []json.RawMessage{json.RawMessage(`{"server":"a"}`), json.RawMessage(`"failed"`)}},
		{"missing connections", `{"status":"ok"}`, []json.RawMessage{}},
		{"invalid connections", `{"status":"ok","connections":{}}`, []json.RawMessage{}},
		{"error", `{"status":"error","connections":[1]}`, nil},
		{"missing status", `{"connections":[1]}`, nil},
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
			got := m.mcpToolListing([]string{"a"}, 100)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}
