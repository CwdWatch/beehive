package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/websocket"
)

func TestBuildCachedWebsocketContinuationBody(t *testing.T) {
	base := json.RawMessage(`{"model":"gpt","input":[{"type":"a"}]}`)
	continuation := ContinuationState{
		LastRequestBody: base, LastResponseID: "resp_1",
		LastResponseItems: []json.RawMessage{json.RawMessage(`{"type":"assistant_item"}`)}, ConnectionID: 42,
	}
	body := json.RawMessage(`{"model":"gpt","input":[{"type":"a"},{"type":"assistant_item"},{"type":"new"}]}`)
	got := BuildCachedWebsocketContinuationBody(body, &continuation, 42)
	var value struct {
		Previous string            `json:"previous_response_id"`
		Input    []json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(got, &value); err != nil {
		t.Fatal(err)
	}
	if value.Previous != "resp_1" || len(value.Input) != 1 || string(value.Input[0]) != `"new"` && string(value.Input[0]) != `{"type":"new"}` {
		t.Fatalf("unexpected cached request: %s", got)
	}
}

func TestBuildCachedWebsocketContinuationRejectsMismatches(t *testing.T) {
	continuation := ContinuationState{
		LastRequestBody: json.RawMessage(`{"model":"gpt","input":[{"type":"a"}]}`),
		LastResponseID:  "resp_1", ConnectionID: 42,
	}
	for _, tc := range []struct {
		body       string
		connection uint64
	}{
		{`{"model":"other","input":[{"type":"a"},{"type":"b"}]}`, 42},
		{`{"model":"gpt","input":[{"type":"a"},{"type":"b"}]}`, 7},
	} {
		body := json.RawMessage(tc.body)
		got := BuildCachedWebsocketContinuationBody(body, &continuation, tc.connection)
		var value map[string]json.RawMessage
		if err := json.Unmarshal(got, &value); err != nil {
			t.Fatal(err)
		}
		if _, ok := value["previous_response_id"]; ok {
			t.Fatalf("unexpected continuation: %s", got)
		}
		if len(value["input"]) == 0 {
			t.Fatalf("lost full input: %s", got)
		}
	}
}

func TestAcquiredWebsocketSendsResponseCreateAndReadsCompletion(t *testing.T) {
	requestSeen := make(chan map[string]any, 1)
	server := httptest.NewServer(testCodexWebsocketHandler(func(conn *websocket.Conn) {
		var payload string
		if err := websocket.Message.Receive(conn, &payload); err != nil {
			return
		}
		var request map[string]any
		if json.Unmarshal([]byte(payload), &request) != nil {
			return
		}
		requestSeen <- request
		_ = websocket.Message.Send(conn, `{"type":"response.completed","response":{"id":"resp_1"}}`)
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connection, err := AcquireWebsocket(ctx, wsURL, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	events, err := connection.SendRequest(ctx, json.RawMessage(`{"model":"gpt"}`))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case request := <-requestSeen:
		if request["type"] != "response.create" || request["model"] != "gpt" {
			t.Fatalf("unexpected request: %#v", request)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	seenEvent, seenTerminal := false, false
	for !seenTerminal {
		select {
		case event := <-events:
			if event.Event != nil {
				seenEvent = event.Event["type"] == "response.completed"
			}
			if event.Terminal != nil {
				if event.Terminal.API != nil || event.Terminal.Protocol != nil || event.Terminal.Transport != nil || event.Terminal.Aborted {
					t.Fatalf("terminal: %v", event.Terminal)
				}
				seenTerminal = true
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if !seenEvent {
		t.Fatal("completion event was not forwarded")
	}
}

func TestWebsocketSessionReusesConnectionAndReplaysContinuation(t *testing.T) {
	requests := make(chan map[string]any, 2)
	server := httptest.NewServer(testCodexWebsocketHandler(func(conn *websocket.Conn) {
		for i := 0; i < 2; i++ {
			var payload string
			if websocket.Message.Receive(conn, &payload) != nil {
				return
			}
			var request map[string]any
			if json.Unmarshal([]byte(payload), &request) != nil {
				return
			}
			requests <- request
			_ = websocket.Message.Send(conn, `{"type":"response.completed"}`)
		}
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx := context.Background()
	first, err := AcquireWebsocket(ctx, wsURL, nil, "test-session")
	if err != nil {
		t.Fatal(err)
	}
	firstEvents, err := first.SendRequest(ctx, json.RawMessage(`{"model":"gpt","input":[{"type":"user"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	<-requests
	for terminal := false; !terminal; {
		event := <-firstEvents
		terminal = event.Terminal != nil
	}
	state := &ContinuationState{LastRequestBody: json.RawMessage(`{"model":"gpt","input":[{"type":"user"}]}`), LastResponseID: "resp_1", LastResponseItems: []json.RawMessage{json.RawMessage(`{"type":"assistant"}`)}, ConnectionID: first.ConnectionID}
	ReleaseWebsocket(first, true, state)
	second, err := AcquireWebsocket(ctx, wsURL, nil, "test-session")
	if err != nil {
		t.Fatal(err)
	}
	if !second.Reused {
		t.Fatal("session connection was not reused")
	}
	body := second.BuildRequestBody(json.RawMessage(`{"model":"gpt","input":[{"type":"user"},{"type":"assistant"},{"type":"next"}]}`))
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["previous_response_id"] != "resp_1" {
		t.Fatalf("continuation not replayed: %s", body)
	}
	secondEvents, err := second.SendRequest(ctx, body)
	if err != nil {
		t.Fatal(err)
	}
	request := <-requests
	if request["previous_response_id"] != "resp_1" {
		t.Fatalf("cached request not sent: %#v", request)
	}
	for terminal := false; !terminal; {
		event := <-secondEvents
		terminal = event.Terminal != nil
	}
	ReleaseWebsocket(second, false, nil)
}

func TestWebsocketInvalidEventIsProtocolError(t *testing.T) {
	server := httptest.NewServer(testCodexWebsocketHandler(func(conn *websocket.Conn) {
		var request string
		if websocket.Message.Receive(conn, &request) != nil {
			return
		}
		_ = websocket.Message.Send(conn, "not-json")
	}))
	defer server.Close()
	ctx := context.Background()
	connection, err := AcquireWebsocket(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	events, err := connection.SendRequest(ctx, json.RawMessage(`{"model":"gpt"}`))
	if err != nil {
		t.Fatal(err)
	}
	terminal := <-events
	if terminal.Terminal == nil || terminal.Terminal.Protocol == nil || !strings.HasPrefix(terminal.Terminal.Protocol.Message, "Invalid Codex WebSocket JSON:") {
		t.Fatalf("expected JSON protocol failure, got %#v", terminal)
	}
}

func testCodexWebsocketHandler(handler func(*websocket.Conn)) http.Handler {
	return websocket.Server{
		Handler:   websocket.Handler(handler),
		Handshake: func(*websocket.Config, *http.Request) error { return nil },
	}
}
