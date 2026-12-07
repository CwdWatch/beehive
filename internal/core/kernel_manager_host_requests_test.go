package core

import (
	"encoding/json"
	"testing"
)

func TestHostReplyStaysWithOriginalKernelAfterReplacement(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var handlers HostRequestHandlers
	handlers.Register("fake", func(HostRequestPayload) (json.RawMessage, error) {
		close(entered)
		<-release
		return json.RawMessage(`{"value":1}`), nil
	})
	i := NewInner(KernelManagerOptions{HostHandlers: handlers})
	original := make(chan json.RawMessage, 1)
	replacement := make(chan json.RawMessage, 1)
	i.writeProtocolFrame = func(frame json.RawMessage) error { original <- frame; return nil }
	i.startHostRequest("request", json.RawMessage(`{"type":"fake"}`))
	<-entered
	i.guardedMu.Lock()
	i.writeProtocolFrame = func(frame json.RawMessage) error { replacement <- frame; return nil }
	i.guardedMu.Unlock()
	close(release)
	i.hostRequests.Wait()
	select {
	case frame := <-original:
		var reply struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if err := json.Unmarshal(frame, &reply); err != nil || reply.Type != "host_reply" || reply.ID != "request" {
			t.Fatalf("bad original reply: %s, %v", frame, err)
		}
	default:
		t.Fatal("original kernel did not receive its reply")
	}
	select {
	case frame := <-replacement:
		t.Fatalf("replacement received stale reply: %s", frame)
	default:
	}
}
