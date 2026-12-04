package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

// ClientCommandPayload adds connection identity and flattens create config for the worker.
// OrderedObject keeps serde-compatible field order while retaining unknown command fields.
func ClientCommandPayload(command json.RawMessage, clientID string) (string, json.RawMessage, error) {
	var envelope types.OrderedObject
	if err := json.Unmarshal(command, &envelope); err != nil {
		return "", nil, fmt.Errorf("decode daemon command: %w", err)
	}
	payload := envelope
	if nested, ok := envelope.Values["command"]; ok {
		if err := json.Unmarshal(nested, &payload); err != nil {
			return "", nil, fmt.Errorf("decode nested daemon command: %w", err)
		}
	}
	kind := ClientCommandType(command)
	if kind == "" {
		_ = json.Unmarshal(payload.Values["type"], &kind)
	}
	client, _ := json.Marshal(clientID)
	payload.Set("clientId", client)
	if config, ok := payload.Values["config"]; ok {
		var fields types.OrderedObject
		if err := json.Unmarshal(config, &fields); err == nil {
			for _, key := range fields.Keys {
				payload.Set(key, fields.Values[key])
			}
		}
		delete(payload.Values, "config")
	}
	if kind == "attach" || kind == "reattach" {
		var clientCapabilities []string
		if raw, ok := payload.Values["capabilities"]; ok && string(raw) != "null" {
			_ = json.Unmarshal(raw, &clientCapabilities)
		} else {
			clientCapabilities = []string{"attach_snapshot", "event_sequence"}
		}
		clientCapabilities = normalizeClientCapabilities(clientCapabilities)
		clientCapsJSON, _ := json.Marshal(clientCapabilities)
		workerCapsJSON, _ := json.Marshal([]string{"attach_snapshot", "event_sequence", "slim_attach"})
		payload.Set("capabilities", workerCapsJSON)
		payload.Set("clientCapabilities", clientCapsJSON)
	}
	result, err := json.Marshal(payload)
	if err != nil {
		return "", nil, fmt.Errorf("encode worker command: %w", err)
	}
	return kind, result, nil
}

// ClientCommandDomain identifies the first supervisor routing stage that owns a command.
// Commands not handled by a supervisor-side catalog or lifecycle arm fall through to
// schedule routing, whose final arm forwards the command to its addressed worker.
func ClientCommandDomain(command json.RawMessage) string {
	kind := ClientCommandType(command)
	if kind == "delete_saved_session" && hasNoActiveSessionSelector(command) {
		return "saved-session"
	}
	switch {
	case isDaemonCommand(kind):
		return "daemon"
	case isTransportCommand(kind):
		return "transport"
	case isSavedSessionCommand(kind):
		return "saved-session"
	case isLiveSessionCommand(kind):
		return "live-session"
	case isAttachCommand(kind):
		return "attach"
	case isScheduleCommand(kind):
		return "schedule"
	default:
		return "worker-route"
	}
}

// hasNoActiveSessionSelector matches the Rust Option semantics: absent and null
// selectors are catalog operations; an empty string is a present selector.
func hasNoActiveSessionSelector(command json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(command, &fields) != nil {
		return false
	}
	if nested, ok := fields["command"]; ok {
		if json.Unmarshal(nested, &fields) != nil {
			return false
		}
	}
	selector, ok := fields["activeSessionId"]
	return !ok || string(selector) == "null"
}

// normalizeClientCapabilities mirrors the daemon protocol allowlist while preserving
// the client's capability order and duplicates.
func normalizeClientCapabilities(capabilities []string) []string {
	var normalized []string
	for _, capability := range capabilities {
		switch capability {
		case "attach_snapshot", "event_sequence", "slim_attach", "chunked_snapshot",
			"client_owned_sessions", "elide_snapshot_images", "windowed_snapshot":
			normalized = append(normalized, capability)
		}
	}
	return normalized
}

// ClientDispatchResult is the ordered output of one concurrently dispatched client command.
type ClientDispatchResult struct {
	Frames [][]byte
	Stop   bool
}

type clientConnection struct {
	id       string
	clientID string
	clientMu sync.Mutex
	attached *ClientSubscriptions
	pause    *ClientConnectionState
	roster   bool
	rosterMu sync.Mutex
}

func (c *clientConnection) effectiveClientID() string {
	c.clientMu.Lock()
	defer c.clientMu.Unlock()
	return c.clientID
}

func (c *clientConnection) updateClientID(clientID string) {
	c.clientMu.Lock()
	c.clientID = clientID
	c.clientMu.Unlock()
}

type clientEventHub struct {
	mu      sync.Mutex
	clients map[chan json.RawMessage]string
}

var clientEventHubs sync.Map
var clientEventHubOnce sync.Map

func (s *Supervisor) clientEventHub() *clientEventHub {
	hubValue, _ := clientEventHubs.LoadOrStore(s, &clientEventHub{clients: make(map[chan json.RawMessage]string)})
	hub := hubValue.(*clientEventHub)
	onceValue, _ := clientEventHubOnce.LoadOrStore(s, &sync.Once{})
	onceValue.(*sync.Once).Do(func() {
		go func() {
			for event := range s.events {
				hub.mu.Lock()
				for queue := range hub.clients {
					select {
					case queue <- append(json.RawMessage(nil), event...):
					default:
					}
				}
				hub.mu.Unlock()
			}
		}()
	})
	return hub
}

func (h *clientEventHub) subscribe(queue chan json.RawMessage, connectionID string) {
	h.mu.Lock()
	h.clients[queue] = connectionID
	h.mu.Unlock()
}
func (h *clientEventHub) broadcast(frame json.RawMessage, excluded string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for queue, connectionID := range h.clients {
		if excluded != "" && connectionID == excluded {
			continue
		}
		select {
		case queue <- append(json.RawMessage(nil), frame...):
		default:
		}
	}
}
func (h *clientEventHub) unsubscribe(queue chan json.RawMessage) {
	h.mu.Lock()
	delete(h.clients, queue)
	h.mu.Unlock()
}

// ServeClientConnection sends the hello frame, multiplexes client commands and event queues,
// and performs attachment cleanup after the connection exits.
func (s *Supervisor) ServeClientConnection(ctx context.Context, conn net.Conn) error {
	connectionID := NewDisplayID()
	pauseState := NewClientConnectionState()
	pauseState.connectionID = connectionID
	state := &clientConnection{id: connectionID, clientID: connectionID, pause: pauseState}
	targeted := make(chan json.RawMessage, TargetedEventQueueCapacity)
	state.attached = NewClientSubscriptions(connectionID, TargetedEventQueueCapacity)
	state.attached.Queue = targeted
	s.mu.Lock()
	s.clientConnections[connectionID] = connectionID
	s.mu.Unlock()
	eventQueue := make(chan json.RawMessage, EventRingCapacity)
	hub := s.clientEventHub()
	hub.subscribe(eventQueue, connectionID)
	defer conn.Close()
	defer func() {
		hub.unsubscribe(eventQueue)
		s.mu.Lock()
		delete(s.clientConnections, connectionID)
		s.mu.Unlock()
		for _, sessionID := range state.attached.SessionIDs() {
			state.attached.Detach(s.subscribers, sessionID)
			s.detachClientFromWorker(sessionID, state.effectiveClientID())
		}
		s.releaseClientPauses(state.pause, state.effectiveClientID())
		state.pause.PromptAdmissions.CancelAllWaiting()
	}()
	if err := writeClientJSON(conn, daemonHelloFrame(s.options.SocketPath, connectionID)); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	commands := make(chan string, ClientDispatchConcurrency)
	readErr := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(conn)
		for {
			line, err := reader.ReadString('\n')
			if len(line) > 0 {
				select {
				case commands <- strings.TrimSpace(line):
				case <-ctx.Done():
					readErr <- ctx.Err()
					return
				}
			}
			if err != nil {
				readErr <- err
				return
			}
		}
	}()
	results := make(chan ClientDispatchResult, ClientOutboundCapacity)
	slots := make(chan struct{}, ClientDispatchConcurrency)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			if err == io.EOF {
				return nil
			}
			return err
		case line := <-commands:
			if line == "" {
				continue
			}
			slots <- struct{}{}
			go func(line string) {
				defer func() { <-slots }()
				result := s.DispatchClientCommand(ctx, state, line)
				select {
				case results <- result:
				case <-ctx.Done():
				}
			}(line)
		case frame := <-targeted:
			if err := writeClientRawLine(conn, frame); err != nil {
				return err
			}
		case frame := <-eventQueue:
			if err := writeClientRawLine(conn, frame); err != nil {
				return err
			}
		case result := <-results:
			for _, frame := range result.Frames {
				if err := writeClientRawLine(conn, frame); err != nil {
					if result.Stop {
						s.ensureShutdownStarted()
					}
					return err
				}
			}
			if result.Stop {
				s.ensureShutdownStarted()
				return nil
			}
		}
	}
}

func daemonHelloFrame(socketPath, clientID string) json.RawMessage {
	executable, _ := os.Executable()
	startID := GetProcessStartID(uint32(os.Getpid()))
	frame := map[string]any{
		"type": "daemon_hello", "socketPath": socketPath, "protocol": CurrentProtocolInfo(),
		"schemaId": types.DaemonSchemaID, "schemaRevision": types.DaemonSchemaRevision,
		"appVersion": AppVersion(), "clientId": clientID,
		"runtime":              map[string]any{"buildId": "beehive-go", "executablePath": executable},
		"supervisorGeneration": fmt.Sprintf("sup:%d", os.Getpid()), "supervisorPid": os.Getpid(),
		"supervisorOwnerToken": NewDisplayID(), "supervisorSocketPath": socketPath,
		"serverCapabilities": DefaultServerCapabilities(),
	}
	if startID != nil {
		frame["supervisorProcessStartId"] = *startID
	}
	encoded, _ := json.Marshal(frame)
	return encoded
}

func writeClientJSON(writer io.Writer, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return writeClientRawLine(writer, encoded)
}
func writeClientRawLine(writer io.Writer, line []byte) error {
	if _, err := writer.Write(line); err != nil {
		return err
	}
	if len(line) == 0 || line[len(line)-1] != '\n' {
		_, err := writer.Write([]byte{'\n'})
		return err
	}
	return nil
}

func (s *Supervisor) detachClientFromWorker(selector, clientID string) {
	worker, err := s.registry.Resolve(selector)
	if err != nil {
		return
	}
	command := json.RawMessage(fmt.Sprintf(`{"type":"detach","activeSessionId":%q,"clientId":%q}`, worker.WorkerID, clientID))
	typeName, payload, err := ClientCommandPayload(command, clientID)
	if err != nil {
		return
	}
	_, _ = s.RouteCommandReady(context.Background(), worker, typeName, payload, 30*time.Second, SupervisorInternal)
}

// DispatchClientCommand parses one envelope, updates sticky client identity, and returns its
// ordered response frames without blocking the connection's event writer.
func (s *Supervisor) DispatchClientCommand(ctx context.Context, connection *clientConnection, line string) ClientDispatchResult {
	envelope, err := ParseDaemonCommandLine(line)
	if err != nil {
		id, commandType := salvageClientEnvelope(line, err)
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, commandType, err.Error())}}
	}
	if envelope.ClientID != nil {
		connection.updateClientID(*envelope.ClientID)
		s.mu.Lock()
		s.clientConnections[connection.id] = *envelope.ClientID
		s.mu.Unlock()
	}
	if admissionID, hasAdmission := clientPromptAdmission(envelope.Command); hasAdmission {
		selector, _ := ClientActiveSessionSelector(envelope.Command)
		if err := connection.pause.PromptAdmissions.Register(selector, admissionID); err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, "parse", err.Error())}}
		}
	}
	if s.shuttingDown.Load() {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, "Supervisor is shutting down")}}
	}
	command := DaemonCommand{Type: envelope.Type, Payload: envelope.Command}
	clientID := connection.effectiveClientID()
	switch envelope.Type {
	case "ack_result":
		return ClientDispatchResult{}
	case "shutdown", "restart":
		loggedClient, loggedCommand := ShutdownLogFields(clientID, envelope.ID)
		s.logLine(fmt.Sprintf("%s requested by client %s (command %s)", envelope.Type, loggedClient, loggedCommand))
		if !s.shuttingDown.Swap(true) {
			s.clientEventHub().broadcast(DaemonClosingShutdownEvent(), connection.id)
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(envelope.ID, envelope.Type, true, nil, ""), DaemonClosingShutdownEvent()}, Stop: true}
	case "roster_subscribe":
		connection.rosterMu.Lock()
		connection.roster = true
		connection.rosterMu.Unlock()
		return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(s.HandleRosterSubscribe(envelope.ID, envelope.Type))}}
	case "roster_unsubscribe":
		connection.rosterMu.Lock()
		connection.roster = false
		connection.rosterMu.Unlock()
		return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(s.HandleRosterUnsubscribe(envelope.ID, envelope.Type))}}
	case "list":
		var args struct {
			All        *bool   `json:"all"`
			CWD        *string `json:"cwd"`
			SessionDir *string `json:"sessionDir"`
		}
		_ = json.Unmarshal(envelope.Command, &args)
		return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(s.HandleList(ctx, envelope.ID, envelope.Type, args.All, args.CWD, args.SessionDir))}}
	case "list_saved_sessions":
		response := s.HandleSavedSessionList(envelope.ID, command, nil)
		return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(response)}}
	}
	if selector, ok := ClientActiveSessionSelector(envelope.Command); ok {
		resolution := s.ResolveClientRouteTarget(ctx, envelope.Command, selector, connection.attached)
		if resolution.Handled {
			return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(envelope.ID, envelope.Type, true, nil, "")}}
		}
		if resolution.Error != "" {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, resolution.Error)}}
		}
		typeName, payload, payloadErr := ClientCommandPayload(envelope.Command, clientID)
		if payloadErr != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, payloadErr.Error())}}
		}
		if resolution.ReboundTo != "" {
			var ordered types.OrderedObject
			if json.Unmarshal(payload, &ordered) == nil {
				active, _ := json.Marshal(resolution.ReboundTo)
				ordered.Set("activeSessionId", active)
				payload, _ = json.Marshal(ordered)
			}
			if typeName == "reattach" {
				typeName = "attach"
			}
		}
		workerReply, routeErr := s.RouteCommandReady(ctx, resolution.Worker, typeName, payload, time.Duration(ClientRouteTimeout(command))*time.Millisecond, ClientRequest)
		if routeErr != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, routeErr.Error())}}
		}
		response, responseErr := workerReply.TypedResponse()
		if responseErr != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, responseErr.Error())}}
		}
		return ClientDispatchResult{Frames: [][]byte{stampClientResponse(response, envelope.ID, envelope.Type)}}
	}
	return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, "Supervisor cannot route daemon command: "+envelope.Type)}}
}

func marshalClientFailure(id, typeName, message string) []byte {
	return marshalClientResponse(id, typeName, false, nil, message)
}
func marshalClientResponse(id, typeName string, success bool, data any, message string) []byte {
	response := map[string]any{"type": "response", "command": typeName, "success": success}
	if id != "" {
		response["id"] = id
	}
	if data != nil {
		response["data"] = data
	}
	if message != "" {
		response["error"] = message
	}
	encoded, _ := json.Marshal(response)
	return encoded
}
func marshalDaemonResponse(response DaemonResponse) []byte {
	encoded, _ := json.Marshal(response)
	return encoded
}
func stampClientResponse(response json.RawMessage, id, commandType string) []byte {
	var ordered types.OrderedObject
	if json.Unmarshal(response, &ordered) != nil {
		return marshalClientFailure(id, commandType, "invalid worker response")
	}
	if id != "" {
		encoded, _ := json.Marshal(id)
		ordered.Set("id", encoded)
	}
	encoded, err := json.Marshal(ordered)
	if err != nil {
		return marshalClientFailure(id, commandType, err.Error())
	}
	return encoded
}

func clientPromptAdmission(command json.RawMessage) (string, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(command, &fields) != nil {
		return "", false
	}
	raw, ok := fields["admissionId"]
	if !ok || string(raw) == "null" {
		return "", false
	}
	var id string
	if json.Unmarshal(raw, &id) != nil {
		return "", false
	}
	return id, true
}

func (s *Supervisor) releaseClientPauses(connection *ClientConnectionState, clientID string) {
	entries := s.inputPauses.RemoveConnection(connection.ConnectionID())
	for _, entry := range entries {
		worker := s.registry.Get(entry.WorkerID)
		if worker == nil || worker.RouteState().Retired() {
			continue
		}
		command := map[string]any{
			"type": "release_session_input_pause", "activeSessionId": entry.ActiveSessionID,
			"pauseId": entry.PauseID, "clientId": clientID, "connectionId": connection.ConnectionID(),
		}
		payload, err := json.Marshal(command)
		if err != nil {
			continue
		}
		_, _ = s.RouteCommandReady(context.Background(), worker, "release_session_input_pause", payload, 30*time.Second, SupervisorInternal)
	}
}

func salvageClientEnvelope(line string, parseErr error) (string, string) {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal([]byte(line), &fields)
	var id, commandType string
	_ = json.Unmarshal(fields["id"], &id)
	if parseErr == nil {
		return id, "parse"
	}
	var envelopeErr DaemonEnvelopeParseError
	if typed, ok := parseErr.(DaemonEnvelopeParseError); ok {
		envelopeErr = typed
	}
	if envelopeErr.Kind == "unknown_command" {
		commandType = envelopeErr.Message
	} else if envelopeErr.Kind == "invalid" {
		_ = json.Unmarshal(fields["type"], &commandType)
		if commandType == "command" {
			var nested map[string]json.RawMessage
			_ = json.Unmarshal(fields["command"], &nested)
			_ = json.Unmarshal(nested["type"], &commandType)
		}
	}
	if commandType == "" || commandType == "command" {
		commandType = "parse"
	}
	return id, commandType
}
