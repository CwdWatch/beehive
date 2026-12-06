package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const (
	attachedDaemonHandshakeTimeout = 3 * time.Second
	attachedDaemonRequestTimeout   = 30 * time.Second
)

type attachedDaemonResponse struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   *string         `json:"error"`
}

type attachedDaemonResult struct {
	data any
	err  error
}

type attachedDaemonEvent struct {
	frame map[string]any
	ack   chan struct{}
}

type attachedDaemonLink struct {
	conn            net.Conn
	clientID        string
	protocolVersion uint32

	writeMu sync.Mutex
	mu      sync.Mutex
	pending map[string]chan attachedDaemonResult
	closed  bool
	err     error
	once    sync.Once
	nextID  atomic.Uint64

	hello  chan map[string]any
	events chan attachedDaemonEvent
	done   chan struct{}
}

func newAttachedDaemonLink(conn net.Conn) *attachedDaemonLink {
	link := &attachedDaemonLink{
		conn:     conn,
		clientID: fmt.Sprintf("acp:%d", os.Getpid()),
		pending:  make(map[string]chan attachedDaemonResult),
		hello:    make(chan map[string]any, 1),
		events:   make(chan attachedDaemonEvent, 128),
		done:     make(chan struct{}),
	}
	go link.readLoop()
	return link
}

func connectAttachedDaemonLink(ctx context.Context, socketPath string) (*attachedDaemonLink, error) {
	if socketPath == "" {
		return nil, errors.New("daemon socket path is empty")
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, attachedDaemonHandshakeTimeout)
	conn, err := types.ConnectTransport(dialCtx, socketPath)
	cancelDial()
	if err != nil {
		return nil, fmt.Errorf("connect to daemon: %w", err)
	}
	link := newAttachedDaemonLink(conn)
	helloCtx, cancelHello := context.WithTimeout(ctx, attachedDaemonHandshakeTimeout)
	err = link.awaitHello(helloCtx)
	cancelHello()
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	return link, nil
}

func (l *attachedDaemonLink) awaitHello(ctx context.Context) error {
	select {
	case hello := <-l.hello:
		if hello["type"] != "daemon_hello" {
			return fmt.Errorf("unexpected daemon handshake frame %q", hello["type"])
		}
		version := uint32(types.DaemonProtocolVersion)
		if protocol, ok := attachedMap(hello["protocol"]); ok {
			_, hasName := protocol["name"].(string)
			if number, ok := protocol["version"].(json.Number); hasName && ok {
				if n, err := strconv.ParseUint(string(number), 10, 64); err == nil && n < uint64(version) {
					version = uint32(n)
				}
			}
		}
		l.protocolVersion = version
		return nil
	case <-l.done:
		l.mu.Lock()
		err := l.err
		l.mu.Unlock()
		if err == nil {
			err = io.EOF
		}
		return fmt.Errorf("daemon closed during handshake: %w", err)
	case <-ctx.Done():
		return fmt.Errorf("daemon handshake: %w", ctx.Err())
	}
}

func (l *attachedDaemonLink) readLoop() {
	// Only the reader sends events, so it must also close the channel.
	defer close(l.events)
	reader := bufio.NewReader(l.conn)
	for {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var frame map[string]any
			if jsonErr := json.Unmarshal(bytes.TrimSpace(line), &frame); jsonErr == nil {
				if frame["type"] == "daemon_hello" {
					decoder := json.NewDecoder(bytes.NewReader(line))
					decoder.UseNumber()
					if err := decoder.Decode(&frame); err != nil {
						continue
					}
				}
				l.handleFrame(frame)
			}
		}
		if err != nil {
			l.fail(err)
			return
		}
	}
}

func (l *attachedDaemonLink) handleFrame(frame map[string]any) {
	switch frame["type"] {
	case "daemon_hello":
		select {
		case l.hello <- frame:
		default:
		}
	case "response":
		var response attachedDaemonResponse
		raw, err := json.Marshal(frame)
		if err == nil {
			err = json.Unmarshal(raw, &response)
		}
		if err != nil {
			return
		}
		l.mu.Lock()
		pending := l.pending[response.ID]
		delete(l.pending, response.ID)
		l.mu.Unlock()
		if pending == nil {
			return
		}
		if !response.Success {
			message := "daemon request failed"
			if response.Error != nil && *response.Error != "" {
				message = *response.Error
			}
			pending <- attachedDaemonResult{err: errors.New(message)}
			return
		}
		var data any
		if len(response.Data) != 0 && string(response.Data) != "null" {
			if err := json.Unmarshal(response.Data, &data); err != nil {
				pending <- attachedDaemonResult{err: err}
				return
			}
		}
		pending <- attachedDaemonResult{data: data}
	case "session_event", "heartbeats_changed", "heartbeat_changed", "event":
		event := attachedDaemonEvent{frame: frame, ack: make(chan struct{})}
		select {
		case l.events <- event:
		case <-l.done:
			return
		}
		select {
		case <-event.ack:
		case <-l.done:
		}
	}
}

func (l *attachedDaemonLink) fail(err error) {
	l.once.Do(func() {
		l.mu.Lock()
		l.closed = true
		l.err = err
		pending := l.pending
		l.pending = make(map[string]chan attachedDaemonResult)
		close(l.done)
		l.mu.Unlock()
		for _, response := range pending {
			response <- attachedDaemonResult{err: err}
		}
	})
}

func (l *attachedDaemonLink) Close() error {
	l.fail(net.ErrClosed)
	return l.conn.Close()
}

func (l *attachedDaemonLink) request(ctx context.Context, command any, timeout time.Duration) (any, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	id := "acp-" + strconv.FormatUint(l.nextID.Add(1), 10)
	pending := make(chan attachedDaemonResult, 1)
	l.mu.Lock()
	if l.closed {
		err := l.err
		l.mu.Unlock()
		if err == nil {
			err = io.EOF
		}
		return nil, err
	}
	l.pending[id] = pending
	l.mu.Unlock()
	envelope := map[string]any{
		"type":     "command",
		"id":       id,
		"protocol": map[string]any{"name": types.DaemonProtocolName, "version": l.protocolVersion},
		"clientId": l.clientID,
		"command":  command,
	}
	encoded, err := json.Marshal(envelope)
	if err == nil {
		encoded = append(encoded, '\n')
		l.writeMu.Lock()
		for len(encoded) > 0 && err == nil {
			var written int
			written, err = l.conn.Write(encoded)
			if err == nil && written == 0 {
				err = io.ErrShortWrite
			}
			encoded = encoded[written:]
		}
		l.writeMu.Unlock()
	}
	if err != nil {
		l.mu.Lock()
		delete(l.pending, id)
		l.mu.Unlock()
		_ = l.Close()
		return nil, err
	}
	select {
	case result := <-pending:
		return result.data, result.err
	case <-ctx.Done():
		l.mu.Lock()
		delete(l.pending, id)
		l.mu.Unlock()
		return nil, ctx.Err()
	case <-l.done:
		select {
		case result := <-pending:
			return result.data, result.err
		default:
			l.mu.Lock()
			err := l.err
			l.mu.Unlock()
			if err == nil {
				err = io.EOF
			}
			return nil, err
		}
	}
}

func (l *attachedDaemonLink) requestCommand(commandType string, fields map[string]any, timeout time.Duration) (any, error) {
	command := make(map[string]any, len(fields)+1)
	command["type"] = commandType
	for key, value := range fields {
		command[key] = value
	}
	return l.request(context.Background(), command, timeout)
}

func attachedMap(value any) (map[string]any, bool) {
	m, ok := value.(map[string]any)
	return m, ok
}

func attachedString(value any) string {
	text, _ := value.(string)
	return text
}

func attachedUint(value any) uint64 {
	switch n := value.(type) {
	case float64:
		if n > 0 {
			return uint64(n)
		}
	case json.Number:
		value, _ := n.Int64()
		if value > 0 {
			return uint64(value)
		}
	case uint64:
		return n
	case uint32:
		return uint64(n)
	case int:
		if n > 0 {
			return uint64(n)
		}
	}
	return 0
}

func attachedDecode[T any](value any) (T, error) {
	var decoded T
	raw, err := json.Marshal(value)
	if err != nil {
		return decoded, err
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return decoded, err
	}
	return decoded, nil
}

func attachedResponseMap(value any) (map[string]any, error) {
	if value == nil {
		return nil, errors.New("daemon response has no data")
	}
	m, ok := attachedMap(value)
	if !ok {
		return nil, errors.New("daemon response data is not an object")
	}
	return m, nil
}

func attachedCommandMap(value any) (map[string]any, error) {
	if value == nil {
		return nil, errors.New("missing daemon create command")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var command map[string]any
	if err := json.Unmarshal(raw, &command); err != nil {
		return nil, fmt.Errorf("decode daemon create command: %w", err)
	}
	if nested, ok := attachedMap(command["command"]); ok {
		command = nested
	}
	if commandType := attachedString(command["type"]); commandType == "" {
		commandType = attachedString(command["Type"])
		if commandType != "" {
			payload, ok := command["payload"]
			if !ok {
				payload = command["Payload"]
			}
			fields, ok := attachedMap(payload)
			if ok {
				command = make(map[string]any, len(fields)+1)
				for key, field := range fields {
					command[key] = field
				}
				command["type"] = commandType
			}
		}
	}
	if attachedString(command["type"]) == "" {
		command["type"] = "create"
	}
	if attachedString(command["type"]) != "create" {
		return nil, fmt.Errorf("daemon create command has type %q", command["type"])
	}
	delete(command, "Type")
	delete(command, "Payload")
	delete(command, "id")
	return command, nil
}

type attachedAcpBackend struct {
	link    *attachedDaemonLink
	options DaemonAcpOptions
	state   *AcpDaemonState
}

var (
	_ AcpDaemonLifecycleBackend = (*attachedAcpBackend)(nil)
	_ AcpIncomingBackend        = (*attachedAcpBackend)(nil)
	_ AcpStopBackend            = (*attachedAcpBackend)(nil)
)

func (b *attachedAcpBackend) command(commandType string, fields map[string]any) (any, error) {
	return b.link.requestCommand(commandType, fields, attachedDaemonRequestTimeout)
}

func (b *attachedAcpBackend) CreateSession(command any) (map[string]any, error) {
	create, err := attachedCommandMap(command)
	if err != nil {
		return nil, err
	}
	data, err := b.link.request(context.Background(), create, attachedDaemonRequestTimeout)
	if err != nil {
		return nil, err
	}
	return attachedResponseMap(data)
}

func (b *attachedAcpBackend) AttachSession(activeSessionID string) error {
	_, err := b.command("attach", map[string]any{"activeSessionId": activeSessionID})
	return err
}

func (b *attachedAcpBackend) DetachSession(activeSessionID string) error {
	_, err := b.command("detach", map[string]any{"activeSessionId": activeSessionID})
	return err
}

func (b *attachedAcpBackend) CompleteOwnedSession(activeSessionID string) error {
	_, err := b.command("complete_owned_session", map[string]any{"activeSessionId": activeSessionID})
	return err
}

func (b *attachedAcpBackend) CancelOwnedAdmission(activeSessionID, admissionID string) error {
	_, err := b.command("cancel_prompt_admission", map[string]any{"activeSessionId": activeSessionID, "admissionId": admissionID, "cancelOwned": true})
	return err
}

func (b *attachedAcpBackend) ConnectionState(activeSessionID string) (map[string]any, error) {
	data, err := b.command("get_connection_state", map[string]any{"activeSessionId": activeSessionID})
	if err != nil {
		return nil, err
	}
	return attachedResponseMap(data)
}

func (b *attachedAcpBackend) GetConnectionState(activeSessionID string) (map[string]any, error) {
	return b.ConnectionState(activeSessionID)
}

func (b *attachedAcpBackend) AvailableModels(activeSessionID string) ([]PickerModelChoice, error) {
	data, err := b.command("get_available_models", map[string]any{"activeSessionId": activeSessionID})
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, errors.New("daemon available-model response has no data")
	}
	reply, err := attachedDecode[struct {
		Models []PickerModelChoice `json:"models"`
	}](data)
	return reply.Models, err
}

func (b *attachedAcpBackend) GetAvailableModels(activeSessionID string) ([]PickerModelChoice, error) {
	return b.AvailableModels(activeSessionID)
}

func (b *attachedAcpBackend) SetModel(activeSessionID, provider, modelID string) error {
	_, err := b.command("set_model", map[string]any{"activeSessionId": activeSessionID, "provider": provider, "modelId": modelID})
	return err
}

func (b *attachedAcpBackend) SetThinkingLevel(activeSessionID, level string) error {
	_, err := b.command("set_thinking_level", map[string]any{"activeSessionId": activeSessionID, "level": level})
	return err
}

func (b *attachedAcpBackend) ReplaceAcpMcpServers(activeSessionID, ownerID string, servers []core.AcpMcpServerConfig) error {
	if servers == nil {
		servers = []core.AcpMcpServerConfig{}
	}
	_, err := b.command("replace_acp_mcp_servers", map[string]any{"activeSessionId": activeSessionID, "ownerId": ownerID, "servers": servers})
	return err
}

func (b *attachedAcpBackend) ClearAcpMcpServers(activeSessionID, ownerID string) error {
	return b.ReplaceAcpMcpServers(activeSessionID, ownerID, []core.AcpMcpServerConfig{})
}

func (b *attachedAcpBackend) RlmChildren(activeSessionID string) ([]map[string]any, error) {
	data, err := b.command("get_rlm_children", map[string]any{"activeSessionId": activeSessionID})
	if err != nil {
		return nil, err
	}
	response, err := attachedResponseMap(data)
	if err != nil {
		return nil, err
	}
	rows, ok := response["children"].([]any)
	if !ok {
		return nil, errors.New("daemon RLM-child response has no children array")
	}
	return attachedMaps(rows), nil
}

func (b *attachedAcpBackend) PromptRlmChildren(activeSessionID string) ([]any, error) {
	children, err := b.RlmChildren(activeSessionID)
	if err != nil {
		return nil, err
	}
	result := make([]any, len(children))
	for i, child := range children {
		result[i] = child
	}
	return result, nil
}

func (b *attachedAcpBackend) AcquireInputPause(activeSessionID, leaseKey string) (string, error) {
	data, err := b.command("acquire_session_input_pause", map[string]any{"activeSessionId": activeSessionID, "leaseKey": leaseKey})
	if err != nil {
		return "", err
	}
	response, err := attachedResponseMap(data)
	if err != nil {
		return "", err
	}
	pauseID := attachedString(response["pauseId"])
	if pauseID == "" {
		return "", errors.New("daemon returned an empty input-pause id")
	}
	return pauseID, nil
}

func (b *attachedAcpBackend) AbortAndClearQueue(activeSessionID string) error {
	_, err := b.command("abort_and_clear_queue", map[string]any{"activeSessionId": activeSessionID})
	return err
}

func (b *attachedAcpBackend) WaitForIdle(activeSessionID string) error {
	_, err := b.command("wait_for_idle", map[string]any{"activeSessionId": activeSessionID})
	return err
}

func (b *attachedAcpBackend) CancelRlmChild(activeSessionID, childID string) error {
	_, err := b.command("cancel_rlm_child", map[string]any{"activeSessionId": activeSessionID, "childId": childID})
	return err
}

func (b *attachedAcpBackend) ReleaseInputPause(activeSessionID, pauseID string) error {
	_, err := b.command("release_session_input_pause", map[string]any{"activeSessionId": activeSessionID, "pauseId": pauseID})
	return err
}

func (b *attachedAcpBackend) ListSavedSessions(activeSessionID string, limit uint64, cursor *string) (map[string]any, error) {
	fields := map[string]any{"activeSessionId": activeSessionID, "scope": nil}
	if limit > 0 {
		fields["limit"] = limit
	}
	if cursor != nil {
		fields["cursor"] = *cursor
	}
	data, err := b.command("list_saved_sessions", fields)
	if err != nil {
		return nil, err
	}
	return attachedResponseMap(data)
}

func (b *attachedAcpBackend) OpenSavedSession(sessionID, cwd string, createCommand any) (AcpDaemonBinding, []map[string]any, error) {
	b.state.mu.Lock()
	bound := b.state.Binding
	b.state.mu.Unlock()
	catalog, err := b.ListSavedSessions(bound.ActiveSessionID, 0, nil)
	if err != nil {
		return AcpDaemonBinding{}, nil, err
	}
	var selected map[string]any
	for _, row := range attachedMaps(catalog["sessions"]) {
		if attachedString(row["id"]) == sessionID {
			selected = row
			break
		}
	}
	if selected == nil {
		return AcpDaemonBinding{}, nil, fmt.Errorf("unknown session: %s", sessionID)
	}
	savedCwd := attachedString(selected["cwd"])
	if savedCwd == "" {
		savedCwd = cwd
	}
	commandValue := createCommand
	if commandValue == nil {
		commandValue = b.options.CreateCommand
	}
	create, err := attachedCommandMap(commandValue)
	if err != nil {
		return AcpDaemonBinding{}, nil, err
	}
	create["sessionPath"] = selected["path"]
	delete(create, "noSession")
	create["lifecycle"] = "resident"
	if config, ok := attachedMap(create["config"]); ok {
		config["cwd"] = savedCwd
	}
	created, err := b.CreateSession(create)
	if err != nil {
		return AcpDaemonBinding{}, nil, err
	}
	activeSessionID := attachedString(created["activeSessionId"])
	if activeSessionID == "" {
		return AcpDaemonBinding{}, nil, errors.New("daemon create response has no active session id")
	}
	if activeSessionID == bound.ActiveSessionID {
		history, err := b.fetchHistory(activeSessionID)
		return bound, history, err
	}
	binding := AcpDaemonBinding{
		ActiveSessionID: activeSessionID,
		SessionID:       attachedString(created["sessionId"]),
		Cwd:             attachedString(created["cwd"]),
		MCPOwnerID:      bound.MCPOwnerID,
	}
	if binding.SessionID == "" {
		binding.SessionID = sessionID
	}
	if binding.Cwd == "" {
		binding.Cwd = savedCwd
	}
	if err := b.AttachSession(activeSessionID); err != nil {
		return AcpDaemonBinding{}, nil, err
	}
	history, err := b.fetchHistory(activeSessionID)
	if err != nil {
		_ = b.DetachSession(activeSessionID)
		return AcpDaemonBinding{}, nil, err
	}
	return binding, history, nil
}

func (b *attachedAcpBackend) fetchHistory(activeSessionID string) ([]map[string]any, error) {
	data, err := b.command("get_messages", map[string]any{"activeSessionId": activeSessionID})
	if err != nil {
		return nil, err
	}
	response, err := attachedResponseMap(data)
	if err != nil {
		return nil, err
	}
	rows, ok := response["messages"].([]any)
	if !ok {
		return nil, errors.New("daemon message response has no messages array")
	}
	return attachedMaps(rows), nil
}

func (b *attachedAcpBackend) Prompt(sessionID, admissionID, text string, images []AcpImageBlock) (<-chan map[string]any, AcpPromptResponse, error) {
	content := make([]map[string]any, 0, len(images))
	for _, image := range images {
		content = append(content, map[string]any{"type": "image", "data": image.Data, "mimeType": image.MimeType})
	}
	fields := map[string]any{
		"activeSessionId":   sessionID,
		"message":           text,
		"streamingBehavior": "followUp",
		"queueIfBusy":       true,
		"admissionId":       admissionID,
	}
	if len(content) > 0 {
		fields["images"] = content
	}
	if _, err := b.link.requestCommand("prompt_and_wait", fields, 0); err != nil {
		return nil, AcpPromptResponse{}, err
	}
	events := make(chan map[string]any)
	close(events)
	return events, AcpPromptResponse{Success: true}, nil
}

func (b *attachedAcpBackend) PromptAutonomousStatus(activeSessionID string, waitForRLMQuiescence bool) (*core.AgentAutonomousStatus, uint64, error) {
	fields := map[string]any{"activeSessionId": activeSessionID}
	if waitForRLMQuiescence {
		fields["waitForRlmQuiescence"] = true
	}
	data, err := b.link.requestCommand("wait_for_headless_completion", fields, 0)
	if err != nil {
		return nil, 0, err
	}
	if data == nil {
		return nil, 0, errors.New("daemon autonomous-status response has no data")
	}
	status, err := attachedDecode[core.AgentAutonomousStatus](data)
	if err != nil {
		return nil, 0, err
	}
	response, _ := attachedMap(data)
	return &status, attachedUint(response["eventSequence"]), nil
}

func attachedMaps(value any) []map[string]any {
	rows, ok := value.([]any)
	if !ok {
		return nil
	}
	maps := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if m, ok := attachedMap(row); ok {
			maps = append(maps, m)
		}
	}
	return maps
}

type attachedAcpEventLoop struct {
	link           *attachedDaemonLink
	state          *AcpDaemonState
	backend        *attachedAcpBackend
	sessionChange  chan struct{}
	stopRefresh    chan chan struct{}
	refreshEnabled bool
	refreshWG      sync.WaitGroup
}

func newAttachedAcpEventLoop(link *attachedDaemonLink, state *AcpDaemonState, backend *attachedAcpBackend) *attachedAcpEventLoop {
	return &attachedAcpEventLoop{
		link: link, state: state, backend: backend,
		sessionChange: make(chan struct{}, 1),
		stopRefresh:   make(chan chan struct{}), refreshEnabled: true,
	}
}

func (l *attachedAcpEventLoop) stopRefreshing() bool {
	ack := make(chan struct{})
	select {
	case l.stopRefresh <- ack:
	case <-l.link.done:
		return false
	}
	select {
	case <-ack:
		return true
	case <-l.link.done:
		return false
	}
}

func (l *attachedAcpEventLoop) notifySessionChanged() {
	select {
	case l.sessionChange <- struct{}{}:
	default:
	}
}

func (l *attachedAcpEventLoop) run() {
	var pending []map[string]any
	for {
		select {
		case event, ok := <-l.link.events:
			if !ok {
				l.flushPending(pending)
				return
			}
			if !l.apply(event.frame) && l.holdPending(event.frame) {
				pending = append(pending, event.frame)
			}
			close(event.ack)
		case <-l.sessionChange:
			pending = l.flushPending(pending)
		case ack := <-l.stopRefresh:
			l.refreshEnabled = false
			close(ack)
		}
	}
}

func (l *attachedAcpEventLoop) flushPending(pending []map[string]any) []map[string]any {
	remaining := pending[:0]
	for _, frame := range pending {
		if !l.apply(frame) && l.holdPending(frame) {
			remaining = append(remaining, frame)
		}
	}
	return remaining
}

func (l *attachedAcpEventLoop) holdPending(frame map[string]any) bool {
	l.state.mu.Lock()
	defer l.state.mu.Unlock()
	if l.state.SessionNewInFlight {
		return true
	}
	if frame["type"] == "session_event" {
		activeSessionID := attachedString(frame["activeSessionId"])
		if l.state.Binding.ActiveSessionID != "" && activeSessionID != l.state.Binding.ActiveSessionID {
			return false
		}
	}
	return l.state.Session == nil && !l.state.SessionCloseDone
}

func (l *attachedAcpEventLoop) apply(frame map[string]any) bool {
	switch frame["type"] {
	case "session_event":
		activeSessionID := attachedString(frame["activeSessionId"])
		l.state.mu.Lock()
		hosted := l.state.Session
		if hosted == nil || hosted.DaemonActiveSessionID != activeSessionID {
			l.state.mu.Unlock()
			return false
		}
		event, ok := attachedMap(frame["event"])
		if !ok {
			l.state.mu.Unlock()
			return true
		}
		if event["type"] == "message_end" {
			message, _ := attachedMap(event["message"])
			if reason := attachedString(message["stopReason"]); reason != "" {
				hosted.AssistantStopReason = reason
			}
		}
		updates := AcpWireUpdates(event, &hosted.Mapping)
		producer := hosted.Producer
		config := hosted.Config
		l.state.mu.Unlock()
		turn := uint64(0)
		if producer != nil {
			turn = producer.ActivePromptTurn()
			for _, update := range updates {
				producer.Publish(update.ToBareValue(), turn, BeehiveEvent, nil)
			}
		}
		if eventType := attachedString(event["type"]); l.refreshEnabled && (eventType == "agent_end" || eventType == "auto_retry_start" || eventType == "auto_retry_end") {
			if producer != nil && config != nil {
				l.refreshWG.Add(1)
				go func(sessionID string, hostedConfig *AcpHostedConfig, currentProducer *AcpUpdateProducer, currentTurn uint64) {
					defer l.refreshWG.Done()
					hostedConfig.Queue.Lock()
					defer hostedConfig.Queue.Unlock()
					_, _ = AcpRefreshWireConfig(l.backend, sessionID, hostedConfig, currentProducer, currentTurn)
				}(activeSessionID, config, producer, turn)
			}
		}
		return true
	case "heartbeats_changed", "heartbeat_changed":
		l.state.mu.Lock()
		hosted := l.state.Session
		if hosted == nil || hosted.Producer == nil {
			l.state.mu.Unlock()
			return false
		}
		producer := hosted.Producer
		l.state.mu.Unlock()
		changed := true
		update := AcpUpdate("session_info_update", map[string]any{"_meta": BeehiveMeta(BeehiveSessionMeta{HeartbeatsChanged: &changed})})
		producer.Publish(update.ToBareValue(), producer.ActivePromptTurn(), BeehiveEvent, nil)
		return true
	case "event":
		if event, ok := attachedMap(frame["event"]); ok && (event["type"] == "heartbeats_changed" || event["type"] == "heartbeat_changed") {
			copy := map[string]any{"type": "heartbeats_changed"}
			return l.apply(copy)
		}
		return true
	default:
		return true
	}
}

func startAttachedAcpWriter(frames <-chan map[string]any, output io.Writer) <-chan error {
	done := make(chan error, 1)
	go func() {
		writer := bufio.NewWriter(output)
		encoder := json.NewEncoder(writer)
		encoder.SetEscapeHTML(false)
		var firstErr error
		for frame := range frames {
			if firstErr != nil {
				continue
			}
			if err := encoder.Encode(frame); err != nil {
				firstErr = err
				continue
			}
			if err := writer.Flush(); err != nil {
				firstErr = err
			}
		}
		done <- firstErr
	}()
	return done
}

func handleAttachedAcpInput(line string, state *AcpDaemonState, backend AcpIncomingBackend, productVersion string, sink AcpFrameSink, handlers, promptHandlers *sync.WaitGroup, events *attachedAcpEventLoop) error {
	if strings.TrimSpace(line) == "" {
		return nil
	}
	incoming, parseError := ParseLine(line)
	if parseError != nil {
		sendAcpFrame(sink, parseError)
		return nil
	}
	params, _ := incoming.Params.(map[string]any)
	if params == nil {
		params = map[string]any{}
	}
	switch incoming.Method {
	case "session/prompt":
		if !incoming.Request {
			return nil
		}
		admissionID, err := acpRandomID()
		if err != nil {
			sendAcpFrame(sink, AcpInternalError(incoming.ID, err.Error()))
			return nil
		}
		ordered := AcpFrameOrderPrefix(incoming.Method, incoming.ID, params, state, admissionID)
		if ordered.Order == AcpFrameRefused {
			sendAcpFrame(sink, AcpInternalError(ordered.ID, ordered.Message))
			return nil
		}
		if ordered.Order == AcpFrameAdmitPrompt {
			promptHandlers.Add(1)
			go func() {
				defer promptHandlers.Done()
				reply := acpRunPromptAdmitted(ordered.ID, params, ordered.AdmissionID, state, backend)
				AcpReleaseTurnSlot(state, ordered.AdmissionID)
				sendAcpFrame(sink, reply)
			}()
		}
	case "session/close":
		if !incoming.Request {
			return nil
		}
		ordered := AcpFrameOrderPrefix(incoming.Method, incoming.ID, params, state, "")
		if ordered.Order == AcpFrameRefused {
			sendAcpFrame(sink, AcpInternalError(ordered.ID, ordered.Message))
			return nil
		}
		if ordered.Order == AcpFrameClose {
			handlers.Add(1)
			go func() {
				defer handlers.Done()
				acpCompleteReservedClose(ordered.ID, ordered.SessionID, state, backend, sink)
				events.notifySessionChanged()
			}()
		}
	case "session/cancel":
		if incoming.Request {
			AcpHandleIncoming(incoming, productVersion, state, backend, sink)
			return nil
		}
		ordered := AcpFrameOrderPrefix(incoming.Method, incoming.ID, params, state, "")
		cancel, _ := ordered.Params.(AcpCancelState)
		handlers.Add(1)
		go func() {
			defer handlers.Done()
			for {
				switch cancel.Order {
				case AcpCancelNone:
					return
				case AcpCancelArmed:
					_ = AcpRunCancelStop(state, backend, cancel.AcpSessionID, cancel.AdmissionID)
					return
				case AcpCancelWaitForClose:
					if cancel.Done != nil {
						<-cancel.Done
					} else {
						AcpWaitForSessionClose(state)
					}
					cancel = AcpArmCancel(state, cancel.AcpSessionID)
				}
			}
		}()
	case "session/new", "session/load":
		AcpHandleIncoming(incoming, productVersion, state, backend, sink)
		events.notifySessionChanged()
	default:
		if !incoming.Request {
			return nil
		}
		handlers.Add(1)
		go func() {
			defer handlers.Done()
			AcpHandleIncoming(incoming, productVersion, state, backend, sink)
			events.notifySessionChanged()
		}()
	}
	return nil
}

// RunDaemonAttachedACPMode serves the newline-delimited ACP protocol on stdin/stdout
// and bridges its session to the supervisor over the configured daemon socket.
func RunDaemonAttachedACPMode(options DaemonAcpOptions) (int, error) {
	link, err := connectAttachedDaemonLink(context.Background(), options.SocketPath)
	if err != nil {
		return 0, err
	}
	sink := make(AcpFrameSink, 128)
	writerDone := startAttachedAcpWriter(sink, os.Stdout)
	state := NewAcpDaemonState(AcpDaemonBinding{})
	backend := &attachedAcpBackend{link: link, options: options, state: state}
	events := newAttachedAcpEventLoop(link, state, backend)
	eventDone := make(chan struct{})
	go func() {
		defer close(eventDone)
		events.run()
	}()
	if err = AcpBindDaemonSession(options, state, backend); err != nil {
		_ = link.Close()
		<-eventDone
		close(sink)
		<-writerDone
		return 0, err
	}
	events.notifySessionChanged()
	productVersion := options.ProductVersion
	if productVersion == "" {
		productVersion = AppVersion()
	}
	var handlers, promptHandlers sync.WaitGroup
	reader := bufio.NewReader(os.Stdin)
	var inputErr error
	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			if err := handleAttachedAcpInput(line, state, backend, productVersion, sink, &handlers, &promptHandlers, events); err != nil {
				inputErr = err
				break
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				inputErr = readErr
			}
			break
		}
	}
	refreshStopped := events.stopRefreshing()
	AcpWaitForSessionClose(state)
	state.mu.Lock()
	binding := state.Binding
	state.mu.Unlock()
	if !binding.ClientOwned {
		handlers.Wait()
		if refreshStopped {
			events.refreshWG.Wait()
		}
	}
	// An owned worker can be blocking a config request. Complete it while the
	// link is still open, then join handlers before closing the output sink.
	teardownErr := AcpTeardownDaemon(state, binding, backend)
	_ = link.Close()
	<-eventDone
	events.refreshWG.Wait()
	handlers.Wait()
	promptHandlers.Wait()
	close(sink)
	writerErr := <-writerDone
	if inputErr != nil {
		return 0, inputErr
	}
	if teardownErr != nil {
		return 0, teardownErr
	}
	if writerErr != nil {
		return 0, writerErr
	}
	return 0, nil
}
