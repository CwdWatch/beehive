package core

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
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
	i.startHostRequest("request", json.RawMessage(`{"type":"fake"}`), i.currentGeneration(), "")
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

func TestShutdownDrainsHostRequestPastOneSecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		var handlers HostRequestHandlers
		handlers.Register("fake", func(HostRequestPayload) (json.RawMessage, error) {
			close(entered)
			<-release
			return json.RawMessage(`null`), nil
		})
		i := NewInner(KernelManagerOptions{HostHandlers: handlers})
		i.startHostRequest("request", json.RawMessage(`{"type":"fake"}`), i.currentGeneration(), "")
		<-entered
		done := make(chan bool, 1)
		go func() { done <- i.performShutdown(KernelShutdownOptions{DrainHostRequests: true}) }()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		select {
		case <-done:
			close(release)
			t.Fatal("shutdown stopped draining an in-flight host request before five seconds")
		default:
		}
		close(release)
		if !<-done {
			t.Fatal("shutdown did not complete after the host request settled")
		}
	})
}

func TestHostReplySerialization(t *testing.T) {
	var handlers HostRequestHandlers
	handlers.Register("fake", func(HostRequestPayload) (json.RawMessage, error) {
		return json.RawMessage(`{"z":"<value>&\u2028\u2029 \\u2028","a":1}`), nil
	})
	i := NewInner(KernelManagerOptions{HostHandlers: handlers})
	frames := make(chan json.RawMessage, 2)
	i.writeProtocolFrame = func(frame json.RawMessage) error { frames <- frame; return nil }
	i.startHostRequest("success\u2028\\u2029", json.RawMessage(`{"type":"fake"}`), i.currentGeneration(), "")
	i.startHostRequest("failure", json.RawMessage(`{"type":"missing"}`), i.currentGeneration(), "")
	i.hostRequests.Wait()
	got := map[string]string{}
	for range 2 {
		frame := <-frames
		var envelope struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(frame, &envelope); err != nil {
			t.Fatal(err)
		}
		got[envelope.ID] = string(frame)
	}
	want := map[string]string{
		"success\u2028\\u2029": "{\"type\":\"host_reply\",\"id\":\"success\u2028\\\\u2029\",\"data\":{\"status\":\"ok\",\"result\":{\"z\":\"<value>&\u2028\u2029 \\\\u2028\",\"a\":1}}}",
		"failure":              `{"type":"host_reply","id":"failure","data":{"status":"error","error":"host request type \"missing\" is not available in this session"}}`,
	}
	for id, expected := range want {
		if got[id] != expected {
			t.Errorf("%s reply = %s, want %s", id, got[id], expected)
		}
	}
}
