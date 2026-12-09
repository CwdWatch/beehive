package ai

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/types"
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
	var request types.OrderedObject
	if json.Unmarshal(body, &request) != nil {
		return body
	}
	id, _ := json.Marshal(continuation.LastResponseID)
	request.Set("previous_response_id", id)
	input, _ := json.Marshal(delta)
	request.Set("input", input)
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
	conn         *codexWebsocketConn
	stop         chan struct{}
	closeOnce    sync.Once
}

type codexWebsocketConn struct {
	net.Conn
	reader    *bufio.Reader
	writeMu   sync.Mutex
	closeOnce sync.Once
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

func websocketConnect(ctx context.Context, rawURL string, headers http.Header) (*codexWebsocketConn, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme != "ws" && parsed.Scheme != "wss" {
		return nil, fmt.Errorf("unsupported websocket scheme %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("missing websocket host")
	}
	dialAddress := parsed.Host
	if _, _, err := net.SplitHostPort(dialAddress); err != nil {
		if parsed.Scheme == "wss" {
			dialAddress = net.JoinHostPort(parsed.Hostname(), "443")
		} else {
			dialAddress = net.JoinHostPort(parsed.Hostname(), "80")
		}
	}
	rawConn, err := (&net.Dialer{}).DialContext(ctx, "tcp", dialAddress)
	if err != nil {
		return nil, err
	}
	connected := false
	defer func() {
		if !connected {
			_ = rawConn.Close()
		}
	}()
	if parsed.Scheme == "wss" {
		tlsConfig := WebSocketTLSConfig().Clone()
		tlsConfig.ServerName = parsed.Hostname()
		tlsConn := tls.Client(rawConn, tlsConfig)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		rawConn = tlsConn
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stopCancel()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	requestURL := *parsed
	if requestURL.Path == "" {
		requestURL.Path = "/"
	}
	request := &http.Request{Method: http.MethodGet, URL: &requestURL, Host: parsed.Host, Header: headers.Clone()}
	if request.Header == nil {
		request.Header = make(http.Header)
	}
	request.Header.Set("Upgrade", "websocket")
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Sec-WebSocket-Key", key)
	request.Header.Set("Sec-WebSocket-Version", "13")
	if err := request.Write(rawConn); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(rawConn)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		return nil, fmt.Errorf("Expected 101 status code")
	}
	acceptHash := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	wantAccept := base64.StdEncoding.EncodeToString(acceptHash[:])
	if response.Header.Get("Sec-WebSocket-Accept") != wantAccept {
		return nil, fmt.Errorf("Mismatch websocket accept header")
	}
	if !strings.EqualFold(response.Header.Get("Upgrade"), "websocket") || !headerHasToken(response.Header.Get("Connection"), "upgrade") {
		return nil, fmt.Errorf("Invalid WebSocket upgrade response")
	}
	connected = true
	return &codexWebsocketConn{Conn: rawConn, reader: reader}, nil
}

func headerHasToken(value, token string) bool {
	for _, item := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(item), token) {
			return true
		}
	}
	return false
}

func (conn *codexWebsocketConn) writeMessage(opcode byte, payload []byte) error {
	conn.writeMu.Lock()
	defer conn.writeMu.Unlock()
	var header []byte
	header = append(header, 0x80|opcode)
	switch length := len(payload); {
	case length < 126:
		header = append(header, 0x80|byte(length))
	case uint64(length) <= 0xffff:
		header = append(header, 0x80|126, byte(length>>8), byte(length))
	default:
		header = append(header, 0x80|127)
		var extended [8]byte
		binary.BigEndian.PutUint64(extended[:], uint64(length))
		header = append(header, extended[:]...)
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	header = append(header, mask[:]...)
	masked := make([]byte, len(payload))
	for i, value := range payload {
		masked[i] = value ^ mask[i%4]
	}
	if _, err := conn.Write(header); err != nil {
		return err
	}
	_, err := conn.Write(masked)
	return err
}

func (conn *codexWebsocketConn) Close() error {
	var err error
	conn.closeOnce.Do(func() {
		_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
		_ = conn.writeMessage(0x8, []byte{0x03, 0xe8})
		err = conn.Conn.Close()
	})
	return err
}

func (conn *codexWebsocketConn) readFrame() (byte, bool, []byte, *WebSocketTransportError) {
	var header [2]byte
	if _, err := io.ReadFull(conn.reader, header[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(strings.ToLower(err.Error()), "closed network connection") {
			failure := WebsocketCloseError(WebsocketCloseCodeAbnormal, WebsocketConnectionEndedReason)
			return 0, false, nil, &failure
		}
		failure := WebsocketCloseError(WebsocketCloseCodeAbnormal, WebsocketConnectionEndedReason)
		return 0, false, nil, &failure
	}
	fin, reserved, opcode := header[0]&0x80 != 0, header[0]&0x70, header[0]&0x0f
	if reserved != 0 {
		failure := WebsocketCloseError(1011, "Compression not implemented yet")
		return 0, false, nil, &failure
	}
	masked, length := header[1]&0x80 != 0, uint64(header[1]&0x7f)
	if masked {
		failure := WebsocketCloseError(WebsocketCloseCodeProtocol, "Protocol error - masked server frame")
		return 0, false, nil, &failure
	}
	if length == 126 {
		var extended [2]byte
		if _, err := io.ReadFull(conn.reader, extended[:]); err != nil {
			failure := WebsocketCloseError(WebsocketCloseCodeAbnormal, WebsocketConnectionEndedReason)
			return 0, false, nil, &failure
		}
		length = uint64(binary.BigEndian.Uint16(extended[:]))
	} else if length == 127 {
		var extended [8]byte
		if _, err := io.ReadFull(conn.reader, extended[:]); err != nil {
			failure := WebsocketCloseError(WebsocketCloseCodeAbnormal, WebsocketConnectionEndedReason)
			return 0, false, nil, &failure
		}
		length = binary.BigEndian.Uint64(extended[:])
	}
	if length > 64*1024*1024 {
		failure := WebsocketCloseError(WebsocketCloseCodeTooBig, "")
		return 0, false, nil, &failure
	}
	if opcode >= 8 && (!fin || length > 125) {
		failure := WebsocketCloseError(WebsocketCloseCodeProtocol, "Protocol error - invalid control frame")
		return 0, false, nil, &failure
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(conn.reader, payload); err != nil {
		failure := WebsocketCloseError(WebsocketCloseCodeAbnormal, WebsocketConnectionEndedReason)
		return 0, false, nil, &failure
	}
	return opcode, fin, payload, nil
}

func (conn *codexWebsocketConn) readMessage() ([]byte, *WebSocketTransportError) {
	var message []byte
	var messageOpcode byte
	for {
		opcode, fin, payload, failure := conn.readFrame()
		if failure != nil {
			return nil, failure
		}
		switch opcode {
		case 0x8:
			code, reason := WebsocketCloseCodeStatus, ""
			if len(payload) == 1 {
				failure := WebsocketCloseError(WebsocketCloseCodeProtocol, "Protocol error - invalid close payload")
				return nil, &failure
			}
			if len(payload) >= 2 {
				code = binary.BigEndian.Uint16(payload)
				reason = string(payload[2:])
			}
			closeFailure := WebsocketCloseError(code, reason)
			return nil, &closeFailure
		case 0x9:
			if err := conn.writeMessage(0xA, payload); err != nil {
				failure := WebsocketCloseError(WebsocketCloseCodeAbnormal, WebsocketConnectionEndedReason)
				return nil, &failure
			}
			continue
		case 0xA:
			continue
		case 0x1, 0x2:
			if messageOpcode != 0 {
				failure := WebsocketCloseError(WebsocketCloseCodeProtocol, "Protocol error - unexpected data frame")
				return nil, &failure
			}
			messageOpcode = opcode
			message = append(message, payload...)
		case 0x0:
			if messageOpcode == 0 {
				failure := WebsocketCloseError(WebsocketCloseCodeProtocol, "Protocol error - unexpected continuation frame")
				return nil, &failure
			}
			message = append(message, payload...)
		default:
			failure := WebsocketCloseError(WebsocketCloseCodeProtocol, "Protocol error - unsupported control frame")
			return nil, &failure
		}
		if len(message) > 64*1024*1024 {
			failure := WebsocketCloseError(WebsocketCloseCodeTooBig, "")
			return nil, &failure
		}
		if fin {
			return message, nil
		}
	}
}

func websocketWorker(conn *codexWebsocketConn, id uint64) *codexWebsocketWorker {
	// commands is unbuffered: a request is accepted only by a running worker loop, and the loop
	// closes stop when it exits, so no request can be left waiting on a dead connection.
	worker := &codexWebsocketWorker{commands: make(chan websocketCommand), connectionID: id, conn: conn, stop: make(chan struct{})}
	go func() {
		defer worker.Close()
		for {
			var command websocketCommand
			select {
			case <-worker.stop:
				return
			case command = <-worker.commands:
			}
			terminal := exchangeWebsocketCommand(conn, command)
			// Terminal events are not optional: a full buffer applies backpressure.
			select {
			case command.events <- WorkerEvent{Terminal: &terminal}:
			case <-command.ctx.Done():
			case <-worker.stop:
			}
			close(command.events)
			if terminal.Transport != nil || terminal.Protocol != nil || terminal.Aborted {
				return
			}
		}
	}()
	return worker
}

func (worker *codexWebsocketWorker) Close() {
	if worker == nil {
		return
	}
	worker.closeOnce.Do(func() {
		close(worker.stop)
		_ = worker.conn.Close()
	})
}

func exchangeWebsocketCommand(conn *codexWebsocketConn, command websocketCommand) CodexStreamError {
	if command.ctx.Err() != nil {
		return CodexStreamError{Aborted: true}
	}
	var request types.OrderedObject
	if json.Unmarshal(command.body, &request) != nil {
		return CodexStreamError{Protocol: ptr(CodexProtocolError{Message: "Invalid Codex WebSocket request JSON"})}
	}
	request.Set("type", json.RawMessage(`"response.create"`))
	stopCancellation := context.AfterFunc(command.ctx, func() { _ = conn.SetDeadline(time.Now()) })
	encoded, err := json.Marshal(request)
	var terminal CodexStreamError
	if err != nil || conn.writeMessage(0x1, encoded) != nil {
		failure := WebsocketCloseError(WebsocketCloseCodeAbnormal, WebsocketConnectionEndedReason)
		terminal.Transport = &failure
	} else {
		terminal = readWebsocketEvents(conn, command.events, command.ctx)
	}
	if !stopCancellation() || command.ctx.Err() != nil {
		return CodexStreamError{Aborted: true}
	}
	return terminal
}

// codexStreamIdleTimeout ends a response stream that sends nothing for this long, so a provider that
// stops mid-response fails the turn (and is retried) instead of hanging the session forever.
var codexStreamIdleTimeout = 5 * time.Minute

func readWebsocketEvents(conn *codexWebsocketConn, events chan WorkerEvent, ctx context.Context) CodexStreamError {
	for {
		if ctx.Err() == nil {
			_ = conn.SetReadDeadline(time.Now().Add(codexStreamIdleTimeout))
			if ctx.Err() != nil {
				_ = conn.SetDeadline(time.Now())
			}
		}
		payload, failure := conn.readMessage()
		if failure != nil {
			return CodexStreamError{Transport: failure}
		}
		var document json.RawMessage
		if err := json.Unmarshal(payload, &document); err != nil {
			return CodexStreamError{Protocol: ptr(CodexProtocolError{Message: "Invalid Codex WebSocket JSON: " + err.Error()})}
		}
		var event map[string]any
		decoder := json.NewDecoder(strings.NewReader(string(document)))
		decoder.UseNumber()
		if err := decoder.Decode(&event); err != nil {
			return CodexStreamError{Protocol: ptr(CodexProtocolError{Message: "Invalid Codex WebSocket JSON: " + err.Error()})}
		}
		// The consumer may normalize the event once it has been sent.
		typ, _ := event["type"].(string)
		select {
		case events <- WorkerEvent{Event: event}:
		case <-ctx.Done():
			return CodexStreamError{Aborted: true}
		}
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
		switch {
		case strings.Contains(cause, "TLS"):
			cause = "TLS handshake failed"
		case strings.Contains(cause, "Expected 101 status code"):
			cause = "Expected 101 status code"
		case strings.Contains(cause, "Mismatch websocket accept header"):
			cause = "Mismatch websocket accept header"
		case strings.Contains(cause, "Invalid WebSocket header"):
			cause = strings.TrimPrefix(cause, "WebSocket connection failed: ")
		default:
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
	case <-connection.worker.stop:
		return nil, CodexStreamError{Transport: ptr(WebsocketCloseError(WebsocketCloseCodeAbnormal, WebsocketConnectionEndedReason))}
	case <-ctx.Done():
		return nil, CodexStreamError{Aborted: true}
	}
}
func (connection *AcquiredConnection) Close() {
	if connection != nil && connection.worker != nil {
		connection.worker.Close()
	}
}

func (connection *AcquiredConnection) BuildRequestBody(body json.RawMessage) json.RawMessage {
	return BuildCachedWebsocketContinuationBody(body, connection.continuation, connection.ConnectionID)
}

func CloseCodexWebsocketSession(sessionID string) {
	codexWebsocketCache.Lock()
	entry := codexWebsocketCache.entries[sessionID]
	delete(codexWebsocketCache.entries, sessionID)
	codexWebsocketCache.Unlock()
	if entry != nil {
		entry.worker.Close()
	}
}

func CloseAllCodexWebsocketSessions() {
	codexWebsocketCache.Lock()
	entries := codexWebsocketCache.entries
	codexWebsocketCache.entries = map[string]*websocketCacheEntry{}
	codexWebsocketCache.Unlock()
	for _, entry := range entries {
		entry.worker.Close()
	}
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
			current.worker.Close()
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
