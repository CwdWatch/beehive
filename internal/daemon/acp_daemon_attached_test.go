package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestOwnedAcpEOFStopsWorkerBeforeWaitingForConfig(t *testing.T) {
	if socket := os.Getenv("BEEHIVE_TEST_OWNED_ACP_SOCKET"); socket != "" {
		_, err := RunDaemonAttachedACPMode(DaemonAcpOptions{SocketPath: socket,
			ActualCwd: "/fixture", ClientOwned: true, CreateCommand: map[string]any{"type": "create"}})
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses a Unix domain socket")
	}
	socket := filepath.Join(t.TempDir(), "a.sock")
	listener, err := types.BindTransport(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	stopAccept := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stopAccept()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOwnedAcpEOFStopsWorkerBeforeWaitingForConfig$")
	command.Env = append(os.Environ(), "BEEHIVE_TEST_OWNED_ACP_SOCKET="+socket)
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	command.Stdout, command.Stderr = io.Discard, os.Stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if command.ProcessState == nil {
			_ = command.Wait()
		}
	})
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
	if err := enc.Encode(map[string]any{"type": "daemon_hello"}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(input, `{"jsonrpc":"2.0","id":1,"method":"session/new","params":{"cwd":"/fixture","mcpServers":[]}}`+"\n"+
		`{"jsonrpc":"2.0","id":2,"method":"session/set_config_option","params":{"sessionId":"saved","configId":"thought_level","value":"high"}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	var heldConfigID string
	sessionReady := false
	for _, want := range []string{"create", "attach", "get_available_models", "get_connection_state", "get_rlm_children", "get_connection_state", "replace_acp_mcp_servers", "complete_owned_session"} {
		var req struct {
			ID      string `json:"id"`
			Command struct {
				Type string `json:"type"`
			} `json:"command"`
		}
		if err := dec.Decode(&req); err != nil {
			t.Fatalf("waiting for %s with config held: %v", want, err)
		}
		if req.Command.Type != want {
			t.Fatalf("command = %s, want %s", req.Command.Type, want)
		}
		var data any
		switch want {
		case "create":
			data = map[string]any{"activeSessionId": "active", "sessionId": "saved"}
		case "get_available_models":
			data = map[string]any{"models": []any{}}
		case "get_connection_state":
			data = map[string]any{}
		case "get_rlm_children":
			data = map[string]any{"children": []any{}}
		}
		if want == "get_connection_state" && sessionReady {
			heldConfigID = req.ID
			if err := input.Close(); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if want == "get_rlm_children" {
			sessionReady = true
		}
		if err := enc.Encode(map[string]any{"type": "response", "id": req.ID, "success": true, "data": data}); err != nil {
			t.Fatal(err)
		}
		if want == "complete_owned_session" {
			_ = enc.Encode(map[string]any{"type": "response", "id": heldConfigID, "success": false, "error": "owned worker completed"})
		}
	}
	if err := command.Wait(); err != nil {
		t.Fatal(err)
	}
}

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

func TestAttachedDaemonCloseUnblocksUnacknowledgedEvent(t *testing.T) {
	client, server := net.Pipe()
	link := newAttachedDaemonLink(client)
	defer link.Close()
	defer server.Close()

	go func() { _, _ = io.WriteString(server, "{\"type\":\"event\"}\n") }()
	select {
	case <-link.events:
		// Leave the event unacknowledged so the reader is blocked in handleFrame.
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
	}
	if err := link.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-link.events:
		if ok {
			t.Fatal("unexpected event after close")
		}
	case <-time.After(time.Second):
		t.Fatal("reader did not exit after close")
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

func TestAttachedHeartbeatChangeIsNotAttributedToActivePrompt(t *testing.T) {
	sink := make(AcpFrameSink, 1)
	producer := NewAcpUpdateProducer("saved", sink)
	producer.CommitSessionNewResponse()
	producer.BeginPrompt()
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.Session = &AcpHostedSession{Producer: producer}
	loop := newAttachedAcpEventLoop(nil, state, nil)
	if !loop.apply(map[string]any{"type": "heartbeats_changed"}) {
		t.Fatal("heartbeat event was not applied")
	}
	frame := <-sink
	update := frame["params"].(map[string]any)["update"].(map[string]any)
	meta := update["_meta"].(map[string]any)[BeehiveMetaNamespace].(map[string]any)
	if meta["promptTurnId"] != json.Number("0") || meta["heartbeatsChanged"] != true {
		t.Fatalf("heartbeat metadata = %#v, want turn 0 and heartbeatsChanged", meta)
	}
}

func TestAttachedTracksOnlyLatestAssistantStop(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.Session = &AcpHostedSession{DaemonActiveSessionID: "active"}
	loop := newAttachedAcpEventLoop(nil, state, nil)
	for _, message := range []map[string]any{
		{"role": "assistant", "stopReason": "length"},
		{"role": "user", "stopReason": "stop"},
	} {
		loop.apply(map[string]any{"type": "session_event", "activeSessionId": "active", "event": map[string]any{"type": "message_end", "message": message}})
	}
	if got := state.Session.AssistantStopReason; got != "length" {
		t.Fatalf("stop reason after user event = %q", got)
	}
	loop.apply(map[string]any{"type": "session_event", "activeSessionId": "active", "event": map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant"}}})
	if got := state.Session.AssistantStopReason; got != "" {
		t.Fatalf("stop reason after assistant event without reason = %q", got)
	}
}

func TestAttachedFetchHistoryMissingMessagesIsEmpty(t *testing.T) {
	for _, data := range []any{nil, map[string]any{}, map[string]any{"messages": "not an array"}} {
		client, server := net.Pipe()
		link := newAttachedDaemonLink(client)
		done := make(chan error, 1)
		go func() {
			defer server.Close()
			var request map[string]any
			if err := json.NewDecoder(server).Decode(&request); err != nil {
				done <- err
				return
			}
			done <- json.NewEncoder(server).Encode(map[string]any{"type": "response", "id": request["id"], "success": true, "data": data})
		}()
		backend := &attachedAcpBackend{link: link}
		history, err := backend.fetchHistory("active")
		if err != nil || len(history) != 0 {
			t.Errorf("data %#v: history = %#v, error = %v; want empty history", data, history, err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		_ = link.Close()
	}
}
