package ai

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
	"golang.org/x/net/websocket"
)

func TestCachedContinuationPreservesRustKeyOrderOnWire(t *testing.T) {
	requests := make(chan string, 1)
	server := httptest.NewServer(testCodexWebsocketHandler(func(conn *websocket.Conn) {
		var payload string
		if websocket.Message.Receive(conn, &payload) == nil {
			requests <- payload
			_ = websocket.Message.Send(conn, `{"type":"response.completed"}`)
		}
	}))
	defer server.Close()
	state := ContinuationState{LastRequestBody: json.RawMessage(`{"z":1,"input":[{"z":2,"a":1}],"a":3}`), LastResponseID: "resp", ConnectionID: 7}
	body := json.RawMessage(`{"z":1,"input":[{"z":2,"a":1}],"a":3}`)
	got := BuildCachedWebsocketContinuationBody(body, &state, 7)
	want := `{"z":1,"input":[],"a":3,"previous_response_id":"resp"}`
	if string(got) != want {
		t.Fatalf("continuation = %s, want %s", got, want)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	connection, err := AcquireWebsocket(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if _, err := connection.SendRequest(ctx, got); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-requests:
		want := `{"z":1,"input":[],"a":3,"previous_response_id":"resp","type":"response.create"}`
		if got != want {
			t.Fatalf("wire = %s, want %s", got, want)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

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
		LastResponseID:  "resp_1", LastResponseItems: []json.RawMessage{json.RawMessage(`{"type":"assistant_item"}`)}, ConnectionID: 42,
	}
	for _, tc := range []struct {
		body       string
		connection uint64
	}{
		{`{"model":"other","input":[{"type":"a"},{"type":"b"}]}`, 42},
		{`{"model":"gpt","input":[{"type":"a"},{"type":"different"}]}`, 42},
		{`{"model":"gpt","input":[{"type":"a"},{"type":"assistant_item"},{"type":"b"}]}`, 7},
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

func TestCodexWebsocketUsagePreservesLargeCounters(t *testing.T) {
	server := httptest.NewServer(testCodexWebsocketHandler(func(conn *websocket.Conn) {
		var request string
		if websocket.Message.Receive(conn, &request) == nil {
			_ = websocket.Message.Send(conn, `{"type":"response.completed","response":{"status":"completed","output":[],"usage":{"input_tokens":9007199254740993,"output_tokens":9007199254740995,"total_tokens":18014398509481989,"input_tokens_details":{"cached_tokens":9007199254740991}}}}`)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	connection, err := AcquireWebsocket(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	events, err := connection.SendRequest(ctx, json.RawMessage(`{"model":"gpt"}`))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		response, _ := event.Event["response"].(map[string]any)
		usage, _ := response["usage"].(map[string]any)
		got := codexProjectedUsage(usage, response, Model{})
		want := types.Usage{Input: 2, Output: 9007199254740995, CacheRead: 9007199254740991, TotalTokens: 18014398509481989}
		if got != want {
			t.Fatalf("usage = %#v, want %#v", got, want)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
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

// A provider that accepts the request and then goes silent used to hang the session forever.
func TestWebsocketSilentStreamTimesOut(t *testing.T) {
	previous := codexStreamIdleTimeout
	codexStreamIdleTimeout = 200 * time.Millisecond
	defer func() { codexStreamIdleTimeout = previous }()
	release := make(chan struct{})
	defer close(release)
	server := httptest.NewServer(testCodexWebsocketHandler(func(conn *websocket.Conn) {
		var request string
		if websocket.Message.Receive(conn, &request) != nil {
			return
		}
		<-release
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
	select {
	case terminal := <-events:
		if terminal.Terminal == nil || terminal.Terminal.Transport == nil {
			t.Fatalf("expected a transport failure, got %#v", terminal)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("silent stream never timed out")
	}
}

func testCodexWebsocketHandler(handler func(*websocket.Conn)) http.Handler {
	return websocket.Server{
		Handler:   websocket.Handler(handler),
		Handshake: func(*websocket.Config, *http.Request) error { return nil },
	}
}

func TestCodexWebsocketTransportFrameErrorsMatchRust(t *testing.T) {
	cases := []struct {
		name, message string
		code          uint16
		frame         []byte
	}{
		{name: "close with reason", code: 1011, message: "WebSocket closed 1011 mock server reason", frame: codexServerFrame(0x8, 0, true, codexClosePayload(1011, "mock server reason"))},
		{name: "message too big without reason", code: 1009, message: "WebSocket closed 1009 message too big", frame: codexServerFrame(0x8, 0, true, codexClosePayload(1009, ""))},
		{name: "close without code", code: 1005, message: "WebSocket closed 1005", frame: codexServerFrame(0x8, 0, true, nil)},
		{name: "fin without close frame", code: 1006, message: "WebSocket closed 1006 Connection ended"},
		{name: "reserved data opcode", code: 1002, message: "WebSocket closed 1002 Protocol error - unsupported control frame", frame: codexServerFrame(0x3, 0, true, nil)},
		{name: "reserved control opcode", code: 1002, message: "WebSocket closed 1002 Protocol error - unsupported control frame", frame: codexServerFrame(0xb, 0, true, nil)},
		{name: "reserved bits", code: 1011, message: "WebSocket closed 1011 Compression not implemented yet", frame: codexServerFrame(0x1, 0x40, true, nil)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			terminal := requestCodexWebsocketTerminalError(t, tc.frame)
			if terminal.Transport == nil || terminal.API != nil || terminal.Protocol != nil || terminal.Aborted {
				t.Fatalf("terminal = %#v, want a transport failure", terminal)
			}
			if terminal.Transport.Error() != tc.message || terminal.Transport.ErrorName() != "WebSocketCloseError" || terminal.Transport.Code == nil || *terminal.Transport.Code != tc.code {
				t.Fatalf("transport = %#v, want code %d and message %q", terminal.Transport, tc.code, tc.message)
			}
		})
	}
}

func TestCodexWebsocketAcquireFailureTextMatchesRust(t *testing.T) {
	t.Run("connection refused", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := AcquireWebsocket(ctx, "ws://127.0.0.1:1/codex/responses", nil, "")
		assertCodexConnectFailure(t, err, "WebSocket connection to 'ws://127.0.0.1:1/codex/responses' failed: Failed to connect")
	})
	for _, status := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
		t.Run(fmt.Sprintf("HTTP %d", status), func(t *testing.T) {
			url, serverDone := startRawCodexWebsocketMock(t, status, "", nil)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, err := AcquireWebsocket(ctx, url, nil, "")
			if err == nil || !strings.HasSuffix(err.Error(), "failed: Expected 101 status code") {
				t.Fatalf("connection error = %v", err)
			}
			assertCodexConnectFailure(t, err, err.Error())
			if serverErr := <-serverDone; serverErr != nil {
				t.Fatal(serverErr)
			}
		})
	}
	t.Run("incorrect accept key", func(t *testing.T) {
		url, serverDone := startRawCodexWebsocketMock(t, http.StatusSwitchingProtocols, "incorrect", nil)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := AcquireWebsocket(ctx, url, nil, "")
		if err == nil || !strings.HasSuffix(err.Error(), "failed: Mismatch websocket accept header") {
			t.Fatalf("connection error = %v", err)
		}
		assertCodexConnectFailure(t, err, err.Error())
		if serverErr := <-serverDone; serverErr != nil {
			t.Fatal(serverErr)
		}
	})
	t.Run("plain HTTP peer for wss", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer server.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		url := "wss" + strings.TrimPrefix(server.URL, "http") + "/codex/responses"
		_, err := AcquireWebsocket(ctx, url, nil, "")
		if err == nil || !strings.HasSuffix(err.Error(), "failed: TLS handshake failed") {
			t.Fatalf("connection error = %v", err)
		}
		assertCodexConnectFailure(t, err, err.Error())
	})
}

func requestCodexWebsocketTerminalError(t *testing.T, frame []byte) CodexStreamError {
	t.Helper()
	url, serverDone := startRawCodexWebsocketMock(t, http.StatusSwitchingProtocols, "", frame)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connection, err := AcquireWebsocket(ctx, url, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	events, err := connection.SendRequest(ctx, json.RawMessage(`{"model":"gpt"}`))
	if err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case event := <-events:
			if event.Terminal != nil {
				if serverErr := <-serverDone; serverErr != nil {
					t.Fatal(serverErr)
				}
				return *event.Terminal
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func startRawCodexWebsocketMock(t *testing.T, status int, acceptOverride string, frame []byte) (string, <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		request, err := http.ReadRequest(reader)
		if err != nil {
			done <- err
			return
		}
		key := request.Header.Get("Sec-WebSocket-Key")
		acceptHash := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		accept := base64.StdEncoding.EncodeToString(acceptHash[:])
		if acceptOverride != "" {
			accept = acceptOverride
		}
		if status == http.StatusSwitchingProtocols {
			_, err = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
		} else {
			_, err = fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Length: 0\r\n\r\n", status, http.StatusText(status))
		}
		if err != nil {
			done <- err
			return
		}
		if status != http.StatusSwitchingProtocols || acceptOverride != "" {
			done <- nil
			return
		}
		if err := consumeClientCodexWebsocketFrame(reader); err != nil {
			done <- err
			return
		}
		if err := writeAll(conn, frame); err != nil {
			done <- err
			return
		}
		done <- nil
	}()
	return "ws://" + listener.Addr().String() + "/codex/responses", done
}

func consumeClientCodexWebsocketFrame(reader *bufio.Reader) error {
	var header [2]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return err
	}
	if header[1]&0x80 == 0 {
		return fmt.Errorf("client frame was not masked")
	}
	length := uint64(header[1] & 0x7f)
	if length == 126 {
		var extended [2]byte
		if _, err := io.ReadFull(reader, extended[:]); err != nil {
			return err
		}
		length = uint64(binary.BigEndian.Uint16(extended[:]))
	} else if length == 127 {
		var extended [8]byte
		if _, err := io.ReadFull(reader, extended[:]); err != nil {
			return err
		}
		length = binary.BigEndian.Uint64(extended[:])
	}
	var mask [4]byte
	if _, err := io.ReadFull(reader, mask[:]); err != nil {
		return err
	}
	_, err := io.CopyN(io.Discard, reader, int64(length))
	return err
}

func codexServerFrame(opcode, reserved byte, fin bool, payload []byte) []byte {
	first := opcode | reserved
	if fin {
		first |= 0x80
	}
	frame := []byte{first}
	if len(payload) < 126 {
		frame = append(frame, byte(len(payload)))
	} else if len(payload) <= 0xffff {
		frame = append(frame, 126, byte(len(payload)>>8), byte(len(payload)))
	} else {
		var extended [8]byte
		binary.BigEndian.PutUint64(extended[:], uint64(len(payload)))
		frame = append(frame, 127)
		frame = append(frame, extended[:]...)
	}
	return append(frame, payload...)
}

func codexClosePayload(code uint16, reason string) []byte {
	payload := []byte{byte(code >> 8), byte(code)}
	return append(payload, reason...)
}

func writeAll(conn net.Conn, payload []byte) error {
	for len(payload) > 0 {
		n, err := conn.Write(payload)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		payload = payload[n:]
	}
	return nil
}

func assertCodexConnectFailure(t *testing.T, err error, want string) {
	t.Helper()
	transport, ok := err.(WebSocketTransportError)
	if !ok || transport.Error() != want || transport.ErrorName() != "Error" || transport.Code != nil {
		t.Fatalf("connection failure = %#v, want %q", err, want)
	}
}

// After a transport failure the worker loop exited but its connection stayed usable for sends:
// the next request sat in the command buffer and the session waited forever.
func TestWebsocketRequestAfterWorkerExitFailsPromptly(t *testing.T) {
	server := httptest.NewServer(testCodexWebsocketHandler(func(conn *websocket.Conn) {
		var request string
		_ = websocket.Message.Receive(conn, &request)
	}))
	defer server.Close()
	ctx := context.Background()
	connection, err := AcquireWebsocket(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	first, err := connection.SendRequest(ctx, json.RawMessage(`{"model":"gpt"}`))
	if err != nil {
		t.Fatal(err)
	}
	for range first {
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if events, err := connection.SendRequest(ctx, json.RawMessage(`{"model":"gpt"}`)); err == nil {
			for range events {
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("request on a dead connection never finished")
	}
}
