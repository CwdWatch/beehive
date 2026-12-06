package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"
)

func TestAttachedAcpSkipsBlankInputLines(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	sink := make(AcpFrameSink, 4)
	var requests, prompts sync.WaitGroup
	for _, line := range []string{"\n", " \t\r\n", "{invalid}\n"} {
		if err := handleAttachedAcpInput(line, state, nil, "", sink, &requests, &prompts, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(sink) != 1 {
		t.Fatalf("got %d responses, want one parse error for the nonblank line", len(sink))
	}
	response := <-sink
	if rpcError, _ := response["error"].(map[string]any); rpcError["code"] != PARSE_ERROR {
		t.Fatalf("invalid JSON should still return a parse error: %#v", response)
	}
}

func TestAcpCancelIsNotificationOnly(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	sink := make(AcpFrameSink, 1)
	var handlers, prompts sync.WaitGroup
	attached := func(frame string) {
		t.Helper()
		if err := handleAttachedAcpInput(frame, state, nil, "", sink, &handlers, &prompts, nil); err != nil {
			t.Fatal(err)
		}
		handlers.Wait()
	}
	const request = `{"jsonrpc":"2.0","id":7,"method":"session/cancel","params":{"sessionId":"s"}}`
	for _, dispatch := range []func(){
		func() { attached(request) },
		func() {
			incoming, err := ParseLine(request)
			if err != nil {
				t.Fatal(err)
			}
			AcpHandleIncoming(incoming, "", state, nil, sink)
		},
	} {
		dispatch()
		select {
		case reply := <-sink:
			if rpcError, _ := reply["error"].(map[string]any); rpcError["code"] != METHOD_NOT_FOUND {
				t.Errorf("cancel request should be rejected: %#v", reply)
			}
		default:
			t.Error("missing error reply to cancel request")
		}
	}
	attached(`{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"s"}}`)
	if len(sink) != 0 {
		t.Fatal("cancel notification produced a reply")
	}
}

type retryCancelBackend struct {
	AcpIncomingBackend
	retried chan struct{}
}

func (b *retryCancelBackend) AcquireInputPause(string, string) (string, error) {
	close(b.retried)
	return "pause", nil
}
func (*retryCancelBackend) AbortAndClearQueue(string) error              { return nil }
func (*retryCancelBackend) WaitForIdle(string) error                     { return nil }
func (*retryCancelBackend) RlmChildren(string) ([]map[string]any, error) { return nil, nil }
func (*retryCancelBackend) ReleaseInputPause(string, string) error       { return nil }

func TestAttachedCancelRetriesAfterCloseFailure(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s", DaemonActiveSessionID: "active"})
	state.AcpCloseHostedSession("s")
	backend := &retryCancelBackend{retried: make(chan struct{})}
	var handlers, prompts sync.WaitGroup
	line := `{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"s"}}`
	if err := handleAttachedAcpInput(line, state, backend, "", make(AcpFrameSink, 1), &handlers, &prompts, nil); err != nil {
		t.Fatal(err)
	}
	state.mu.Lock()
	state.Session.StopFailure = "close failed"
	state.SessionCloseDone = false
	done := state.CloseDone
	state.CloseDone = nil
	close(done)
	state.mu.Unlock()
	handlers.Wait()
	select {
	case <-backend.retried:
	default:
		t.Fatal("cancel did not retry the failed stop")
	}
}

func TestAttachedDaemonHelloProtocolVersion(t *testing.T) {
	for _, tc := range []struct {
		protocol string
		want     uint32
	}{
		{`{"name":"beehive.daemon","version":3}`, 3},
		{`{"name":"beehive.daemon","version":3.5}`, 7},
		{`{"name":"beehive.daemon","version":3.0}`, 7},
		{`{"name":"beehive.daemon","version":99}`, 7},
		{`{"version":3}`, 7},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			client, server := net.Pipe()
			link := newAttachedDaemonLink(client)
			defer link.Close()
			defer server.Close()
			go func() { _, _ = server.Write([]byte(`{"type":"daemon_hello","protocol":` + tc.protocol + "}\n")) }()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := link.awaitHello(ctx); err != nil {
				t.Fatal(err)
			}
			if link.protocolVersion != tc.want {
				t.Fatalf("version = %d, want %d", link.protocolVersion, tc.want)
			}
		})
	}
}

func TestAttachedDaemonLinkMultiplexesResponsesAndEvents(t *testing.T) {
	client, server := net.Pipe()
	link := newAttachedDaemonLink(client)
	defer link.Close()
	defer server.Close()

	serverDone := make(chan error, 1)
	go func() {
		encoder := json.NewEncoder(server)
		if err := encoder.Encode(map[string]any{
			"type":     "daemon_hello",
			"protocol": map[string]any{"name": "beehive.daemon", "version": 7},
		}); err != nil {
			serverDone <- err
			return
		}
		scanner := bufio.NewScanner(server)
		var responses []map[string]any
		for scanner.Scan() {
			var request map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
				serverDone <- err
				return
			}
			command, _ := request["command"].(map[string]any)
			responses = append(responses, map[string]any{
				"id":    request["id"],
				"label": command["type"],
			})
			if len(responses) != 2 {
				continue
			}
			if err := encoder.Encode(map[string]any{"type": "session_event", "activeSessionId": "s", "event": map[string]any{"type": "message_start"}}); err != nil {
				serverDone <- err
				return
			}
			for i := len(responses) - 1; i >= 0; i-- {
				response := responses[i]
				if err := encoder.Encode(map[string]any{"type": "response", "id": response["id"], "success": true, "data": map[string]any{"label": response["label"]}}); err != nil {
					serverDone <- err
					return
				}
			}
			serverDone <- nil
			return
		}
		serverDone <- scanner.Err()
	}()

	helloCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := link.awaitHello(helloCtx); err != nil {
		t.Fatal(err)
	}
	eventFrame := make(chan map[string]any, 1)
	go func() {
		event, ok := <-link.events
		if !ok {
			return
		}
		close(event.ack)
		eventFrame <- event.frame
	}()

	type result struct {
		label string
		data  any
		err   error
	}
	results := make(chan result, 2)
	for _, label := range []string{"first", "second"} {
		label := label
		go func() {
			data, err := link.request(context.Background(), map[string]any{"type": label}, time.Second)
			results <- result{label: label, data: data, err: err}
		}()
	}
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		data, ok := got.data.(map[string]any)
		if !ok || data["label"] != got.label {
			t.Fatalf("%s response = %#v", got.label, got.data)
		}
	}
	select {
	case frame := <-eventFrame:
		if frame["type"] != "session_event" {
			t.Fatalf("event = %#v", frame)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for daemon event")
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}
