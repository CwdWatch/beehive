package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/google/uuid"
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
	var envelopeType string
	_ = json.Unmarshal(envelope.Values["type"], &envelopeType)
	if envelopeType == "" || envelopeType == "command" {
		if nested, ok := envelope.Values["command"]; ok {
			var nestedFields map[string]json.RawMessage
			if err := json.Unmarshal(nested, &nestedFields); err == nil && nestedFields != nil {
				if err := json.Unmarshal(nested, &payload); err != nil {
					return "", nil, fmt.Errorf("decode nested daemon command: %w", err)
				}
			} else if envelopeType == "command" {
				return "", nil, fmt.Errorf("decode nested daemon command: expected command object")
			}
		} else if envelopeType == "command" {
			return "", nil, fmt.Errorf("decode nested daemon command: missing command object")
		}
	}
	kind := ClientCommandType(command)
	if kind == "" {
		_ = json.Unmarshal(payload.Values["type"], &kind)
	}
	if kind == "steer" {
		// Serde writes the tagged variant and declared fields before flattened extras.
		var ordered types.OrderedObject
		for _, key := range []string{"type", "id", "activeSessionId", "message", "content", "images", "streamingBehavior", "queueIfBusy", "expandPromptTemplates", "source", "agentMessageId", "customMessage", "queueKey", "prefixMessages", "admissionId", "rlmNoticeNonce"} {
			if value, ok := payload.Values[key]; ok && string(value) != "null" {
				ordered.Set(key, value)
			}
			delete(payload.Values, key)
		}
		for _, key := range payload.Keys {
			if value, ok := payload.Values[key]; ok {
				ordered.Set(key, value)
			}
		}
		payload = ordered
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
	case LiveSessionCommand(kind):
		return "live-session"
	case isAttachCommand(kind):
		return "attach"
	case ScheduleCommand(kind):
		return "schedule"
	default:
		return "worker-route"
	}
}

// hasNoActiveSessionSelector matches the Rust Option semantics: absent and null
// selectors are catalog operations; an empty string is a present selector.
func hasNoActiveSessionSelector(command json.RawMessage) bool {
	fields := clientCommandFields(command)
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

type clientCommandContext struct {
	ctx        context.Context
	envelope   ParsedDaemonCommand
	command    DaemonCommand
	connection *clientConnection
	clientID   string
}

func (r clientCommandContext) respond(data any, err error) ClientDispatchResult {
	if err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(r.envelope.ID, r.envelope.Type, err.Error())}}
	}
	return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(r.envelope.ID, r.envelope.Type, true, data, "")}}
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
	clients map[chan json.RawMessage]*clientConnection
}

var clientEventHubs sync.Map
var clientEventHubOnce sync.Map

func (s *Supervisor) clientEventHub() *clientEventHub {
	hubValue, _ := clientEventHubs.LoadOrStore(s, &clientEventHub{clients: make(map[chan json.RawMessage]*clientConnection)})
	hub := hubValue.(*clientEventHub)
	onceValue, _ := clientEventHubOnce.LoadOrStore(s, &sync.Once{})
	onceValue.(*sync.Once).Do(func() {
		go func() {
			for event := range s.events {
				hub.broadcastOutbound(BroadcastClients, event)
			}
		}()
	})
	return hub
}

func (h *clientEventHub) subscribe(queue chan json.RawMessage, connection *clientConnection) {
	h.mu.Lock()
	h.clients[queue] = connection
	h.mu.Unlock()
}

func (h *clientEventHub) broadcast(frame json.RawMessage, excluded string) {
	if excluded == "" {
		h.broadcastOutbound(BroadcastClients, frame)
		return
	}
	h.broadcastOutbound(BroadcastExcept(excluded), frame)
}

func (h *clientEventHub) broadcastOutbound(routing ClientRouting, frame json.RawMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for queue, connection := range h.clients {
		deliver := true
		switch route := routing.(type) {
		case broadcastClients:
		case broadcastExceptClient:
			deliver = connection.id != route.ConnectionID
		case rosterSubscribers:
			connection.rosterMu.Lock()
			deliver = connection.roster
			connection.rosterMu.Unlock()
		}
		if !deliver {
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
	hub.subscribe(eventQueue, state)
	defer conn.Close()
	defer func() {
		hub.unsubscribe(eventQueue)
		ownerClientID := state.effectiveClientID()
		s.mu.Lock()
		delete(s.clientConnections, connectionID)
		s.mu.Unlock()
		s.scheduleOwnedWorkerCleanupForClient(ownerClientID)
		for _, sessionID := range state.attached.SessionIDs() {
			state.attached.Detach(s.subscribers, sessionID)
			s.detachClientFromWorker(sessionID, state.effectiveClientID())
		}
		s.releaseClientPauses(state.pause, state.effectiveClientID())
		state.pause.PromptAdmissions.CancelAllWaiting()
	}()
	if err := writeClientJSON(conn, daemonHelloFrame(s.options.SocketPath, connectionID, s.options.AgentDir)); err != nil {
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

func daemonHelloFrame(socketPath, clientID, agentDir string) json.RawMessage {
	executable, _ := os.Executable()
	cwd, _ := os.Getwd()
	factoryEnabled := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, agentDir)).GetFactoryEnabled()
	frame := types.NewOrderedObject()
	put := func(key string, value any) {
		raw, _ := json.Marshal(value)
		frame.Set(key, raw)
	}
	put("type", "daemon_hello")
	put("socketPath", socketPath)
	put("protocol", CurrentProtocolInfo())
	put("schemaId", types.DaemonSchemaID)
	put("schemaRevision", types.DaemonSchemaRevision)
	put("appVersion", AppVersion())
	put("runtime", map[string]any{"buildId": "beehive-go", "executablePath": executable})
	put("supervisorGeneration", fmt.Sprintf("sup:%d", os.Getpid()))
	put("supervisorPid", os.Getpid())
	put("supervisorOwnerToken", uuid.NewString())
	if startID := GetProcessStartID(uint32(os.Getpid())); startID != nil {
		put("supervisorProcessStartId", *startID)
	}
	put("supervisorSocketPath", socketPath)
	put("clientId", clientID)
	put("serverCapabilities", AdvertisedFactoryCapabilities(DefaultServerCapabilities(), factoryEnabled))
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
	envelope, err := parseDaemonCommandLine(line /*requireEnvelope*/, true)
	if err != nil {
		id, commandType := salvageClientEnvelope(line, err)
		response := ResponseFailure(id, commandType, err.Error(), nil)
		return ClientDispatchResult{Frames: [][]byte{ResponseLineBytes(response)}}
	}
	result := s.dispatchParsedClientCommand(ctx, connection, envelope)
	if envelope.hasID && envelope.ID == "" {
		for index, frame := range result.Frames {
			var object types.OrderedObject
			if json.Unmarshal(frame, &object) == nil && string(object.Values["type"]) == `"response"` {
				object.Set("id", json.RawMessage(`""`))
				if encoded, err := json.Marshal(object); err == nil {
					result.Frames[index] = encoded
				}
			}
		}
	}
	return result
}

func (s *Supervisor) dispatchParsedClientCommand(ctx context.Context, connection *clientConnection, envelope ParsedDaemonCommand) ClientDispatchResult {
	// Worker registration must remain available while boot adoption connects workers.
	// All other session operations wait until the complete descriptor scan has settled.
	switch envelope.Type {
	case "worker_register", "worker_roster_delta", "worker_idle_passivation", "shutdown", "restart":
	default:
		if s.adoptionDone != nil {
			select {
			case <-ctx.Done():
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, ctx.Err().Error())}}
			case <-s.adoptionDone:
			}
		}
	}
	if envelope.ClientID != nil {
		connection.updateClientID(*envelope.ClientID)
		s.mu.Lock()
		s.clientConnections[connection.id] = *envelope.ClientID
		s.mu.Unlock()
	}
	admissionID, hasAdmission, err := clientPromptAdmission(envelope.Type, envelope.Command)
	if err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, "parse", err.Error())}}
	}
	if hasAdmission {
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
	request := clientCommandContext{ctx: ctx, envelope: envelope, command: command, connection: connection, clientID: clientID}
	for _, stage := range []func(clientCommandContext) (ClientDispatchResult, bool){
		s.executeDaemonClientCommand,
		s.executeTransportClientCommand,
		s.executeSavedSessionClientCommand,
		s.executeLiveSessionClientCommand,
		s.executeAttachClientCommand,
		s.executeScheduleClientCommand,
	} {
		if result, handled := stage(request); handled {
			return result
		}
	}

	return s.routeClientCommand(request)
}

func (s *Supervisor) routeClientCommand(request clientCommandContext) ClientDispatchResult {
	ctx, envelope, command, connection, clientID := request.ctx, request.envelope, request.command, request.connection, request.clientID

	if selector, ok := ClientActiveSessionSelector(envelope.Command); ok || command.Type == "detach" {
		resolution := s.ResolveClientRouteTarget(ctx, envelope.Command, selector, connection.attached)
		if resolution.Handled {
			if len(resolution.Frames) > 0 {
				return ClientDispatchResult{Frames: [][]byte{stampClientResponse(resolution.Frames[0], envelope.ID, envelope.Type)}}
			}
			return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(envelope.ID, envelope.Type, true, nil, "")}}
		}
		if resolution.Error != "" {
			if DetachShouldSucceed(command.Type, resolution.Error) {
				return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(envelope.ID, envelope.Type, true, nil, "")}}
			}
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
				if typeName == "reattach" {
					ordered.Set("type", json.RawMessage(`"attach"`))
				}
				payload, _ = json.Marshal(ordered)
			}
			if typeName == "reattach" {
				typeName = "attach"
			}
		}
		var nameReservation *SessionNameReservation
		if command.Type == "rename" || command.Type == "set_session_name" {
			var rename struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(envelope.Command, &rename)
			nameReservation, payloadErr = s.reserveRoutedSessionName(resolution.Worker, rename.Name)
			if payloadErr != nil {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, payloadErr.Error())}}
			}
			if nameReservation != nil {
				defer nameReservation.Release()
			}
		}
		admission := ClientRequest
		var killRest map[string]json.RawMessage
		plainKill := false
		var deleteReason *RlmLedgerDeleteReason
		var deleteChildID *string
		if command.Type == "kill" {
			admission = SupervisorInternal
			var fields map[string]json.RawMessage
			if json.Unmarshal(envelope.Command, &fields) == nil {
				killRest = fields
				plainKill = ClientKillIsPlain(envelope.Command, resolution.Worker.DescriptorSnapshot())
				var reason string
				if json.Unmarshal(fields["rlmLedgerDelete"], &reason) == nil && validRlmDeleteReason(reason) {
					value := RlmLedgerDeleteReason(reason)
					deleteReason = &value
					var childID string
					if json.Unmarshal(fields["rlmChildId"], &childID) == nil {
						deleteChildID = &childID
					}
				}
			}
			if deleteReason != nil {
				if err := s.tombstoneSavedRLMChild(ctx, selector, deleteChildID, *deleteReason); err != nil {
					return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, "Failed to delete RLM subagent: "+err.Error())}}
				}
				descriptor := resolution.Worker.DescriptorSnapshot()
				if WorkerProcessGone(ctx, descriptor.PID, descriptor.ProcessStartID) {
					s.finishPlainKillStop(ctx, resolution.Worker, killRest)
					if s.registry.Get(resolution.Worker.WorkerID) != nil {
						return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, "Failed to retire the deleted subagent worker")}}
					}
					return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(envelope.ID, envelope.Type, true, nil, "")}}
				}
			}
			if plainKill {
				if err := s.persistStopTombstoneStop(ctx, resolution.Worker, true); err != nil {
					return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, "Failed to persist the session stop: "+err.Error())}}
				}
			}
		}
		routeTimeout := time.Duration(ClientRouteTimeout(command)) * time.Millisecond
		if deleteReason != nil {
			// A child can be stuck in an uninterruptible turn. Give it a chance to
			// close its descendants, then let supervisor retirement stop it.
			routeTimeout = 2 * time.Second
		}
		workerReply, routeErr := s.RouteCommandReady(ctx, resolution.Worker, typeName, payload, routeTimeout, admission)
		if plainKill {
			s.finishPlainKillStop(ctx, resolution.Worker, killRest)
			if deleteReason != nil && s.registry.Get(resolution.Worker.WorkerID) != nil {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, "Failed to retire the deleted subagent worker")}}
			}
			if deleteReason != nil && IsWorkerRouteError(routeErr, WorkerRouteTimedOut) {
				return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(envelope.ID, envelope.Type, true, nil, "")}}
			}
		}
		if routeErr != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, routeErr.Error())}}
		}
		rebound := resolution.ReboundTo != ""
		if ClientResponseSpliceable(envelope.Command, workerReply.RelayedPayload(), rebound) {
			if workerReply.RelayedSuccess() != nil && *workerReply.RelayedSuccess() && (command.Type == "attach" || command.Type == "reattach") {
				active := workerReply.RelayedActiveSessionID()
				if active != nil {
					s.noteClientAttached(command.Type, resolution.Worker, connection.attached, *active)
				}
			}
			return ClientDispatchResult{Frames: [][]byte{SplicedClientLine(envelope.ID, workerReply.RelayedPayload())}}
		}
		response, responseErr := workerReply.TypedResponse()
		if responseErr != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, "invalid worker response")}}
		}
		var encodedData json.RawMessage
		if response.Data != nil {
			encoded, encodeErr := json.Marshal(response.Data)
			if encodeErr != nil {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, "invalid worker response")}}
			}
			encodedData = encoded
			if command.Type == "get_session_stats" && workerReply.Relayed != nil {
				var raw struct {
					Data json.RawMessage `json:"data"`
				}
				if json.Unmarshal(workerReply.Relayed.Payload, &raw) == nil {
					encodedData = raw.Data
				}
			}
		}
		typed := struct {
			Type      string                 `json:"type"`
			ID        *string                `json:"id"`
			Command   string                 `json:"command"`
			Success   bool                   `json:"success"`
			Data      json.RawMessage        `json:"data,omitempty"`
			Error     *string                `json:"error,omitempty"`
			ErrorInfo *types.DaemonErrorInfo `json:"errorInfo,omitempty"`
		}{Type: "response", ID: response.ID, Command: command.Type, Success: response.Success, Data: encodedData, Error: response.Error, ErrorInfo: response.ErrorInfo}
		if typed.ID == nil {
			typed.ID = &envelope.ID
		}
		if rebound && envelope.Type == "reattach" {
			typed.Command = envelope.Type
		}
		if command.Type == "attach" || command.Type == "reattach" {
			var data map[string]json.RawMessage
			if typed.Success && json.Unmarshal(typed.Data, &data) == nil {
				var reported string
				_ = json.Unmarshal(data["activeSessionId"], &reported)
				if reported != "" {
					s.noteClientAttached(command.Type, resolution.Worker, connection.attached, reported)
					var input struct {
						Capabilities []string `json:"capabilities"`
					}
					_ = json.Unmarshal(envelope.Command, &input)
					caps := normalizeClientCapabilities(input.Capabilities)
					if input.Capabilities == nil {
						caps = []string{"attach_snapshot", "event_sequence"}
					}
					if client, ok := data["client"]; ok {
						var clientData map[string]json.RawMessage
						if json.Unmarshal(client, &clientData) == nil {
							encoded, _ := json.Marshal(caps)
							clientData["capabilities"] = encoded
							client, _ = json.Marshal(clientData)
							data["client"] = client
						}
					}
					typed.Data, _ = json.Marshal(data)
					if WantsChunked(caps) {
						purpose := SnapshotPurpose("attach")
						if command.Type == "reattach" {
							purpose = SnapshotPurpose("replacement")
						}
						frames, _ := s.streamedAttachLines(StreamedAttachResponse{Type: "response", ID: typed.ID, Command: typed.Command, Success: typed.Success, Data: typed.Data}, reported, purpose)
						return ClientDispatchResult{Frames: frames}
					}
				}
			}
		} else if command.Type == "detach" && typed.Success {
			connection.attached.Detach(s.subscribers, resolution.Worker.WorkerID)
		} else if command.Type == "kill" && !plainKill && typed.Success {
			if err := s.stopWorker(ctx, resolution.Worker); err != nil {
				s.logLine("session worker " + resolution.Worker.WorkerID + " stop after kill failed: " + err.Error())
			}
		} else if (command.Type == "rename" || command.Type == "set_session_name") && typed.Success {
			var rename struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(envelope.Command, &rename)
			descriptor := resolution.Worker.DescriptorSnapshot()
			var depth uint64
			_ = json.Unmarshal(descriptor.CreateCommand.Rest["rlmDepth"], &depth)
			if depth >= 1 && descriptor.SessionFile != "" {
				if ledger, err := s.rlmSpawnLedgerFor(nil); err == nil {
					if edges, _, readErr := ledger.Read(); readErr == nil {
						for _, edge := range edges {
							if CanonicalSessionPath(edge.Child) == CanonicalSessionPath(descriptor.SessionFile) && !edge.Deleted {
								_ = ledger.AppendRename(edge.ChildID, edge.Child, rename.Name)
								break
							}
						}
					}
				}
			}
		}
		encoded, _ := json.Marshal(typed)
		return ClientDispatchResult{Frames: [][]byte{stampClientResponse(encoded, envelope.ID, envelope.Type)}}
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
	line := types.DaemonResponse{
		ID: response.ID, Command: response.Type, Success: response.Success, Error: response.Error, ErrorInfo: response.ErrorInfo,
	}
	if response.Data != nil {
		line.Data, _ = marshalProtocolValue(response.Data)
	}
	return ResponseLineBytes(line)
}
func stampClientResponse(response json.RawMessage, id, commandType string) []byte {
	var ordered types.OrderedObject
	if json.Unmarshal(response, &ordered) != nil {
		return marshalClientFailure(id, commandType, "invalid worker response")
	}
	if _, public := ordered.Values["type"]; !public {
		// The private worker frame omits the public response discriminator.
		ordered.Set("type", json.RawMessage(`"response"`))
		copy(ordered.Keys[1:], ordered.Keys[:len(ordered.Keys)-1])
		ordered.Keys[0] = "type"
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

func clientPromptAdmission(commandType string, command json.RawMessage) (string, bool, error) {
	if commandType != "prompt" && commandType != "prompt_and_wait" {
		return "", false, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(command, &fields); err != nil {
		return "", false, err
	}
	raw, ok := fields["admissionId"]
	if !ok {
		return "", false, nil
	}
	var id *string
	if err := json.Unmarshal(raw, &id); err != nil {
		return "", false, fmt.Errorf("admissionId must be a string")
	}
	if id == nil {
		return "", false, nil
	}
	return *id, true, nil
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

const ownedWorkerDisconnectGrace = 30 * time.Second

// scheduleOwnedWorkerCleanupForClient arms cleanup only after the owner's last connection closes.
func (s *Supervisor) scheduleOwnedWorkerCleanupForClient(clientID string) {
	s.mu.Lock()
	connected := false
	for _, id := range s.clientConnections {
		if id == clientID {
			connected = true
			break
		}
	}
	s.mu.Unlock()
	if connected {
		return
	}
	for _, resident := range s.registry.List() {
		descriptor := resident.DescriptorSnapshot()
		if descriptor.OwnerClientID != nil && *descriptor.OwnerClientID == clientID {
			s.scheduleOwnedWorkerCleanup(resident)
		}
	}
}

// scheduleOwnedWorkerCleanup stops a client-owned worker after its owner disconnects.
func (s *Supervisor) scheduleOwnedWorkerCleanup(resident *ResidentWorker) {
	descriptor := resident.DescriptorSnapshot()
	if descriptor.OwnerClientID == nil || *descriptor.OwnerClientID == "" {
		return
	}
	owner := *descriptor.OwnerClientID
	s.mu.Lock()
	connected := false
	for _, id := range s.clientConnections {
		if id == owner {
			connected = true
			break
		}
	}
	s.mu.Unlock()
	if connected || s.shuttingDown.Load() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	generation := resident.SetOwnerCleanup(cancel)
	go func() {
		defer cancel()
		timer := time.NewTimer(ownedWorkerDisconnectGrace)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if !resident.FinishOwnerCleanup(generation) {
			return
		}
		if s.shuttingDown.Load() {
			return
		}
		s.mu.Lock()
		connected := false
		for _, id := range s.clientConnections {
			if id == owner {
				connected = true
				break
			}
		}
		s.mu.Unlock()
		if connected {
			return
		}
		current := s.registry.Get(resident.WorkerID)
		if current != resident {
			return
		}
		latest := resident.DescriptorSnapshot()
		if latest.OwnerClientID == nil || *latest.OwnerClientID != owner {
			return
		}
		if !resident.OwnerCleanupGenerationCurrent(generation) {
			return
		}
		if err := s.stopWorker(context.Background(), resident); err != nil {
			s.logLine(fmt.Sprintf("could not clean up client-owned worker %s: %v", resident.WorkerID, err))
			return
		}
		s.logLine(fmt.Sprintf("stopped client-owned worker %s after its owner %s disconnected", resident.WorkerID, owner))
	}()
}

func salvageClientEnvelope(line string, parseErr error) (*string, string) {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal([]byte(line), &fields)
	var id *string
	var commandType string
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
