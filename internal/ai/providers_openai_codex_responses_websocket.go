package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"
)

const SessionWebsocketCacheTTLMS uint64 = 300000
const CodexWebsocketBeta = OpenAIBetaResponsesWebsockets

type ContinuationState struct {
	LastRequestBody   json.RawMessage
	LastResponseID    string
	LastResponseItems []json.RawMessage
	ConnectionID      uint64
}
type WebSocketFrame struct {
	Opcode  byte
	Payload []byte
}

var nextCodexConnectionID atomic.Uint64

func NextCodexConnectionID() uint64 { return nextCodexConnectionID.Add(1) }
func BunWebsocketConnectFailure(url, cause string) WebSocketTransportError {
	return NewWebSocketRuntimeError("WebSocket connection to '" + url + "' failed: " + cause)
}
func WebsocketCloseError(code uint16, reason string) WebSocketTransportError {
	return NewWebSocketCloseError(code, reason)
}
func WebsocketProtocolError(message string) CodexProtocolError {
	return CodexProtocolError{Message: message}
}
func BuildCachedWebsocketRequestBody(previous json.RawMessage, responseID string, items []json.RawMessage) json.RawMessage {
	var body map[string]json.RawMessage
	if json.Unmarshal(previous, &body) != nil || body == nil {
		return json.RawMessage(`{}`)
	}
	id, _ := json.Marshal(responseID)
	body["previous_response_id"] = id
	var input []json.RawMessage
	_ = json.Unmarshal(body["input"], &input)
	input = append(input, items...)
	body["input"], _ = json.Marshal(input)
	out, _ := json.Marshal(body)
	return out
}

// GetCachedWebsocketInputDelta returns the suffix after the prior request and its response items,
// but only when every other request parameter and the entire prefix match.
func GetCachedWebsocketInputDelta(body json.RawMessage, continuation ContinuationState) ([]json.RawMessage, bool) {
	var current, prior map[string]json.RawMessage
	if json.Unmarshal(body, &current) != nil || json.Unmarshal(continuation.LastRequestBody, &prior) != nil || current == nil || prior == nil {
		return nil, false
	}
	strip := func(value map[string]json.RawMessage) map[string]json.RawMessage {
		copy := make(map[string]json.RawMessage, len(value))
		for key, item := range value {
			if key != "input" && key != "previous_response_id" {
				copy[key] = item
			}
		}
		return copy
	}
	var currentOther, priorOther any
	if json.Unmarshal(marshalCodexWebsocketJSON(strip(current)), &currentOther) != nil || json.Unmarshal(marshalCodexWebsocketJSON(strip(prior)), &priorOther) != nil || !reflect.DeepEqual(currentOther, priorOther) {
		return nil, false
	}
	var currentInput, priorInput []json.RawMessage
	if !strings.HasPrefix(strings.TrimSpace(string(current["input"])), "[") || !strings.HasPrefix(strings.TrimSpace(string(prior["input"])), "[") || json.Unmarshal(current["input"], &currentInput) != nil || json.Unmarshal(prior["input"], &priorInput) != nil {
		return nil, false
	}
	baseline := append(append([]json.RawMessage(nil), priorInput...), continuation.LastResponseItems...)
	if len(currentInput) < len(baseline) {
		return nil, false
	}
	for i := range baseline {
		var left, right any
		if json.Unmarshal(currentInput[i], &left) != nil || json.Unmarshal(baseline[i], &right) != nil || !reflect.DeepEqual(left, right) {
			return nil, false
		}
	}
	return currentInput[len(baseline):], true
}

func marshalCodexWebsocketJSON(value any) []byte {
	data, _ := json.Marshal(value)
	return data
}

// BuildCachedWebsocketContinuationBody uses a response-id delta only on the connection that
// produced it. Otherwise it returns the full request body unchanged.
func BuildCachedWebsocketContinuationBody(body json.RawMessage, continuation *ContinuationState, connectionID uint64) json.RawMessage {
	if continuation == nil || continuation.ConnectionID != connectionID || continuation.LastResponseID == "" {
		return body
	}
	delta, ok := GetCachedWebsocketInputDelta(body, *continuation)
	if !ok {
		return body
	}
	var request map[string]json.RawMessage
	if json.Unmarshal(body, &request) != nil || request == nil {
		return body
	}
	request["previous_response_id"], _ = json.Marshal(continuation.LastResponseID)
	request["input"], _ = json.Marshal(delta)
	out, err := json.Marshal(request)
	if err != nil {
		return body
	}
	return out
}

type WorkerEvent struct {
	Event    map[string]any
	Terminal *CodexStreamError
}

type websocketCommand struct {
	body   json.RawMessage
	events chan WorkerEvent
	ctx    context.Context
}
type codexWebsocketWorker struct {
	commands     chan websocketCommand
	connectionID uint64
	conn         *websocket.Conn
}
type websocketCacheEntry struct {
	worker       *codexWebsocketWorker
	busy         bool
	generation   uint64
	continuation *ContinuationState
}

var codexWebsocketCache = struct {
	sync.Mutex
	entries map[string]*websocketCacheEntry
}{entries: map[string]*websocketCacheEntry{}}

type AcquiredConnection struct {
	worker         *codexWebsocketWorker
	SessionID      string
	Reused, Cached bool
	ConnectionID   uint64
	continuation   *ContinuationState
}

func websocketConnect(ctx context.Context, rawURL string, headers http.Header) (*websocket.Conn, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	originScheme := "http"
	if parsed.Scheme == "wss" {
		originScheme = "https"
	}
	origin := originScheme + "://" + parsed.Host + "/"
	config, err := websocket.NewConfig(rawURL, origin)
	if err != nil {
		return nil, err
	}
	config.Header = headers.Clone()
	conn, err := config.DialContext(ctx)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func websocketWorker(conn *websocket.Conn, id uint64) *codexWebsocketWorker {
	worker := &codexWebsocketWorker{commands: make(chan websocketCommand, 1), connectionID: id, conn: conn}
	go func() {
		defer conn.Close()
		for command := range worker.commands {
			if command.ctx != nil && command.ctx.Err() != nil {
				sendWebsocketTerminal(command.events, CodexStreamError{Aborted: true})
				return
			}
			var request map[string]any
			if json.Unmarshal(command.body, &request) != nil {
				sendWebsocketTerminal(command.events, CodexStreamError{Protocol: ptr(CodexProtocolError{Message: "Invalid Codex WebSocket request JSON"})})
				continue
			}
			request["type"] = "response.create"
			encoded, err := json.Marshal(request)
			if err == nil {
				err = websocket.Message.Send(conn, string(encoded))
			}
			if err != nil {
				sendWebsocketTerminal(command.events, CodexStreamError{Transport: ptr(WebsocketCloseError(WebsocketCloseCodeAbnormal, WebsocketConnectionEndedReason))})
				return
			}
			cancelRead := make(chan struct{})
			if command.ctx != nil {
				go func() {
					select {
					case <-command.ctx.Done():
						_ = conn.SetReadDeadline(time.Now())
					case <-cancelRead:
					}
				}()
			}
			terminal := readWebsocketEvents(conn, command.events, command.ctx)
			close(cancelRead)
			if command.ctx != nil && command.ctx.Err() != nil {
				terminal = CodexStreamError{Aborted: true}
			}
			sendWebsocketTerminal(command.events, terminal)
			if terminal.Transport != nil || terminal.Protocol != nil || terminal.Aborted {
				return
			}
			_ = conn.SetReadDeadline(time.Time{})
		}
	}()
	return worker
}

func sendWebsocketTerminal(events chan WorkerEvent, terminal CodexStreamError) {
	copy := terminal
	select {
	case events <- WorkerEvent{Terminal: &copy}:
	default:
	}
}

func readWebsocketEvents(conn *websocket.Conn, events chan WorkerEvent, ctx context.Context) CodexStreamError {
	for {
		var text string
		err := websocket.Message.Receive(conn, &text)
		if err != nil {
			if errors.Is(err, io.EOF) || strings.Contains(strings.ToLower(err.Error()), "closed network connection") {
				return CodexStreamError{Transport: ptr(WebsocketCloseError(WebsocketCloseCodeAbnormal, WebsocketConnectionEndedReason))}
			}
			return CodexStreamError{Transport: ptr(WebsocketCloseError(WebsocketCloseCodeProtocol, "Protocol error - "+err.Error()))}
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(text), &event); err != nil {
			return CodexStreamError{Protocol: ptr(CodexProtocolError{Message: "Invalid Codex WebSocket JSON: " + err.Error()})}
		}
		select {
		case events <- WorkerEvent{Event: event}:
		case <-ctx.Done():
			return CodexStreamError{Aborted: true}
		}
		typ, _ := event["type"].(string)
		if typ == "response.completed" || typ == "response.done" || typ == "response.incomplete" {
			return CodexStreamError{}
		}
	}
}

func AcquireWebsocket(ctx context.Context, rawURL string, headers http.Header, sessionID string) (*AcquiredConnection, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if sessionID != "" {
		codexWebsocketCache.Lock()
		if entry := codexWebsocketCache.entries[sessionID]; entry != nil && !entry.busy {
			entry.busy = true
			entry.generation++
			continuation := entry.continuation
			entry.continuation = nil
			codexWebsocketCache.Unlock()
			return &AcquiredConnection{worker: entry.worker, SessionID: sessionID, Reused: true, Cached: true, ConnectionID: entry.worker.connectionID, continuation: continuation}, nil
		}
		codexWebsocketCache.Unlock()
	}
	conn, err := websocketConnect(ctx, rawURL, headers)
	if err != nil {
		cause := err.Error()
		if strings.Contains(cause, "TLS") {
			cause = "TLS handshake failed"
		} else if strings.Contains(cause, "status") || strings.Contains(cause, "handshake") {
			cause = "Expected 101 status code"
		} else {
			cause = "Failed to connect"
		}
		return nil, BunWebsocketConnectFailure(rawURL, cause)
	}
	id := NextCodexConnectionID()
	worker := websocketWorker(conn, id)
	acquired := &AcquiredConnection{worker: worker, SessionID: sessionID, ConnectionID: id}
	if sessionID != "" {
		codexWebsocketCache.Lock()
		if current := codexWebsocketCache.entries[sessionID]; current == nil || !current.busy {
			codexWebsocketCache.entries[sessionID] = &websocketCacheEntry{worker: worker, busy: true}
			acquired.Cached = true
		}
		codexWebsocketCache.Unlock()
	}
	return acquired, nil
}

func (connection *AcquiredConnection) SendRequest(ctx context.Context, body json.RawMessage) (<-chan WorkerEvent, error) {
	if connection == nil || connection.worker == nil {
		return nil, NewWebSocketRuntimeError("WebSocket request cancelled")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, CodexStreamError{Aborted: true}
	}
	events := make(chan WorkerEvent, 64)
	command := websocketCommand{body: append(json.RawMessage(nil), body...), events: events, ctx: ctx}
	select {
	case connection.worker.commands <- command:
		return events, nil
	case <-ctx.Done():
		return nil, CodexStreamError{Aborted: true}
	}
}
func (connection *AcquiredConnection) Close() {
	if connection != nil && connection.worker != nil {
		_ = connection.worker.conn.Close()
	}
}

func (connection *AcquiredConnection) BuildRequestBody(body json.RawMessage) json.RawMessage {
	return BuildCachedWebsocketContinuationBody(body, connection.continuation, connection.ConnectionID)
}

func ReleaseWebsocket(connection *AcquiredConnection, keep bool, continuation *ContinuationState) {
	if connection == nil {
		return
	}
	if connection.SessionID == "" || !keep || !connection.Cached {
		connection.Close()
		if connection.SessionID != "" {
			codexWebsocketCache.Lock()
			if entry := codexWebsocketCache.entries[connection.SessionID]; entry != nil && entry.worker.connectionID == connection.ConnectionID {
				delete(codexWebsocketCache.entries, connection.SessionID)
			}
			codexWebsocketCache.Unlock()
		}
		return
	}
	codexWebsocketCache.Lock()
	entry := codexWebsocketCache.entries[connection.SessionID]
	if entry == nil || entry.worker.connectionID != connection.ConnectionID {
		codexWebsocketCache.Unlock()
		connection.Close()
		return
	}
	entry.busy = false
	entry.continuation = continuation
	entry.generation++
	generation := entry.generation
	codexWebsocketCache.Unlock()
	time.AfterFunc(time.Duration(SessionWebsocketCacheTTLMS)*time.Millisecond, func() {
		codexWebsocketCache.Lock()
		current := codexWebsocketCache.entries[connection.SessionID]
		if current != nil && current.generation == generation && !current.busy {
			delete(codexWebsocketCache.entries, connection.SessionID)
		}
		codexWebsocketCache.Unlock()
		if current != nil && current.generation == generation && !current.busy {
			_ = current.worker.conn.Close()
		}
	})
}

func TakeWebsocketContinuation(sessionID string, connectionID uint64) *ContinuationState {
	codexWebsocketCache.Lock()
	defer codexWebsocketCache.Unlock()
	entry := codexWebsocketCache.entries[sessionID]
	if entry == nil || entry.worker.connectionID != connectionID {
		return nil
	}
	continuation := entry.continuation
	entry.continuation = nil
	return continuation
}
