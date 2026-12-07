package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/csmoke66/beehive/internal/core"
)

// AcpDaemonLifecycleBackend is the connection-level daemon command surface.
type AcpDaemonLifecycleBackend interface {
	AcpSessionAdmissionBackend
	CreateSession(command any) (map[string]any, error)
	AttachSession(activeSessionID string) error
	CancelOwnedAdmission(activeSessionID, admissionID string) error
}

// AcpBindDaemonSession creates and attaches the per-connection daemon worker.
func AcpBindDaemonSession(options AcpDaemonOptions, state *AcpDaemonState, backend AcpDaemonLifecycleBackend) error {
	owner, err := acpRandomID()
	if err != nil {
		return err
	}
	summary, err := backend.CreateSession(options.CreateCommand)
	if err != nil {
		return err
	}
	active, _ := summary["activeSessionId"].(string)
	session, _ := summary["sessionId"].(string)
	binding := AcpDaemonBinding{ActiveSessionID: active, SessionID: session, Cwd: options.ActualCwd, ClientOwned: options.ClientOwned, MCPOwnerID: owner}
	state.mu.Lock()
	state.Binding = binding
	state.mu.Unlock()
	if err = backend.AttachSession(active); err != nil {
		_ = AcpTeardownDaemon(state, binding, backend)
		return err
	}
	return nil
}
func acpRandomID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

// AcpTeardownDaemon mirrors EOF teardown: cancel an admitted turn, release
// both pause classes, clear wire MCP state, then end owned workers.
func AcpTeardownDaemon(state *AcpDaemonState, binding AcpDaemonBinding, backend AcpDaemonLifecycleBackend) error {
	state.mu.Lock()
	hosted := state.Session
	state.Session = nil
	pauseID := state.ClosedInputPauseID
	state.ClosedInputPauseID = ""
	state.ClosedInputPauseKey = ""
	state.mu.Unlock()
	var first error
	if hosted != nil {
		if hosted.Turn != nil {
			if err := backend.CancelOwnedAdmission(binding.ActiveSessionID, hosted.Turn.AdmissionID); err != nil && first == nil {
				first = err
			}
		}
		if hosted.InputPauseID != "" {
			if err := backend.ReleaseInputPause(binding.ActiveSessionID, hosted.InputPauseID); err != nil && first == nil {
				first = err
			}
		}
	}
	if pauseID != "" {
		if err := backend.ReleaseInputPause(binding.ActiveSessionID, pauseID); err != nil && first == nil {
			first = err
		}
	}
	if err := backend.ClearAcpMcpServers(binding.ActiveSessionID, binding.MCPOwnerID); err != nil && first == nil {
		first = err
	}
	if binding.ClientOwned {
		if err := backend.CompleteOwnedSession(binding.ActiveSessionID); err != nil && first == nil {
			first = err
		}
	}
	if hosted != nil {
		hosted.Config.Queue.Lock()
		hosted.Config.Queue.Unlock()
		hosted.Producer.Close()
	}
	return first
}

// ValidateInitialize enforces the ACP initialize protocolVersion number field.
func ValidateInitialize(id any, params map[string]any) (map[string]any, bool) {
	value, ok := params["protocolVersion"]
	if ok {
		switch value.(type) {
		case float64, float32, int, int64, uint64:
			return nil, true
		}
	}
	received := "undefined"
	if ok {
		switch value.(type) {
		case string:
			received = "string"
		case bool:
			received = "boolean"
		case nil:
			received = "null"
		case map[string]any, []any:
			received = "object"
		default:
			return nil, true
		}
	}
	data := map[string]any{"_errors": []any{}, "protocolVersion": map[string]any{"_errors": []string{fmt.Sprintf("Invalid input: expected number, received %s", received)}}}
	return ErrorResponse(id, INVALID_PARAMS, "Invalid params", data), false
}

// AcpHandleInitialize validates protocol version before returning host capabilities.
func AcpHandleInitialize(id any, params map[string]any, version string, sink AcpFrameSink) {
	if response, ok := ValidateInitialize(id, params); !ok {
		sendAcpFrame(sink, response)
		return
	}
	raw, err := json.Marshal(AcpInitializeResultForVersion(version))
	var result map[string]any
	if err == nil {
		err = json.Unmarshal(raw, &result)
	}
	if err != nil {
		sendAcpFrame(sink, AcpInternalError(id, err.Error()))
		return
	}
	sendAcpFrame(sink, AcpJSONRPCResponse(id, result))
}

// AcpHandleSessionNew applies admission and publishes the one hosted session.
func AcpHandleSessionNew(id any, params map[string]any, state *AcpDaemonState, backend AcpSessionAdmissionBackend, sink AcpFrameSink) {
	state.mu.Lock()
	binding := state.Binding
	state.mu.Unlock()
	AcpAdmitSession(id, params, binding, nil, false, state, backend, sink)
}

// AcpCloseBackend combines worker stop commands with connection lifecycle.
type AcpCloseBackend interface {
	AcpDaemonLifecycleBackend
	AcpStopBackend
}

// AcpHandleSessionClose fences prompt admission, stops the worker and holds its
// input pause until the next hosted session or connection teardown.
func AcpHandleSessionClose(id any, params map[string]any, state *AcpDaemonState, backend AcpCloseBackend, sink AcpFrameSink) {
	sessionID, _ := params["sessionId"].(string)
	if !state.AcpCloseHostedSession(sessionID) {
		sendAcpFrame(sink, ErrorResponse(id, INTERNAL_ERROR, "Internal error", map[string]any{"details": "Unknown ACP session: " + sessionID}))
		return
	}
	acpCompleteReservedClose(id, sessionID, state, backend, sink)
}

func acpCompleteReservedClose(id any, sessionID string, state *AcpDaemonState, backend AcpCloseBackend, sink AcpFrameSink) {
	state.mu.Lock()
	cancelDone := state.CancelDone
	state.mu.Unlock()
	if cancelDone != nil {
		<-cancelDone
	}
	if err := AcpRunClose(state, backend, sessionID, ""); err != nil {
		sendAcpFrame(sink, AcpInternalError(id, err.Error()))
		return
	}
	sendAcpFrame(sink, AcpJSONRPCResponse(id, map[string]any{}))
}

// AcpRunClose performs the close-specific stop sequence and fences the producer.
func AcpRunClose(state *AcpDaemonState, backend AcpCloseBackend, sessionID, admissionID string) error {
	state.mu.Lock()
	hosted := state.Session
	if hosted == nil || hosted.AcpSessionID != sessionID {
		state.mu.Unlock()
		return fmt.Errorf("Unknown ACP session: %s", sessionID)
	}
	daemonID := hosted.DaemonActiveSessionID
	key := hosted.InputPauseKey
	if key == "" {
		key = sessionID + "/stop"
		hosted.InputPauseKey = key
	}
	if hosted.Turn != nil {
		hosted.Turn.Cancelled = true
		if admissionID == "" {
			admissionID = hosted.Turn.AdmissionID
		}
	}
	hosted.Cancelling = true
	state.mu.Unlock()
	pauseID, err := backend.AcquireInputPause(daemonID, key)
	if err == nil {
		state.mu.Lock()
		if state.Session != nil && state.Session.AcpSessionID == sessionID {
			state.Session.InputPauseID = pauseID
		}
		state.mu.Unlock()
		err = backend.AbortAndClearQueue(daemonID)
	}
	if err == nil && admissionID != "" {
		_ = backend.CancelOwnedAdmission(daemonID, admissionID)
	}
	if err == nil {
		err = backend.WaitForIdle(daemonID)
	}
	if err == nil {
		children, e := backend.RlmChildren(daemonID)
		err = e
		if err == nil {
			for _, child := range children {
				if childID := strValue(child["id"]); childID != "" {
					if e = backend.CancelRlmChild(daemonID, childID); e != nil && err == nil {
						err = e
					}
				}
			}
		}
	}
	if err == nil {
		state.mu.Lock()
		hosted = state.Session
		state.mu.Unlock()
		if hosted != nil && hosted.Config != nil {
			hosted.Config.Queue.Lock()
			hosted.Config.Queue.Unlock()
		}
		if hosted != nil && hosted.Producer != nil {
			hosted.Producer.Close()
		}
		_ = backend.ClearAcpMcpServers(daemonID, state.Binding.MCPOwnerID)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	done := state.CloseDone
	if err != nil {
		if state.Session != nil && state.Session.AcpSessionID == sessionID {
			state.Session.Cancelling = false
			state.Session.StopFailure = err.Error()
		}
		state.SessionCloseDone = false
		state.ClosingSessionID = ""
		state.CloseDone = nil
		if done != nil {
			close(done)
		}
		return err
	}
	state.ClosedInputPauseID = pauseID
	state.ClosedInputPauseKey = key
	if state.Session != nil && state.Session.AcpSessionID == sessionID {
		state.Session.InputPauseID = ""
		state.Session.InputPauseKey = ""
		state.Session.StopFailure = ""
	}
	state.AcpDetachClosedSessionLocked(sessionID)
	return nil
}

// AcpIncomingBackend provides the worker operations used by ACP JSON-RPC methods.
type AcpIncomingBackend interface {
	AcpCloseBackend
	AcpSavedSessionBackend
	AcpPromptBackend
	AcpConfigWire
}

// AcpHandleIncoming routes an ACP request to its daemon-backed handler.
func AcpHandleIncoming(incoming Incoming, version string, state *AcpDaemonState, backend AcpIncomingBackend, sink AcpFrameSink) {
	if !incoming.Request {
		return
	}
	params, _ := incoming.Params.(map[string]any)
	if params == nil {
		params = map[string]any{}
	}
	switch incoming.Method {
	case "initialize":
		AcpHandleInitialize(incoming.ID, params, version, sink)
	case "session/new":
		AcpHandleSessionNew(incoming.ID, params, state, backend, sink)
	case "session/list":
		AcpHandleSessionList(incoming.ID, params, state, backend, sink)
	case "session/load":
		binding, history, ok := AcpHandleSessionLoad(incoming.ID, params, state, backend, sink)
		if ok {
			AcpAdmitSession(incoming.ID, params, binding, history, true, state, backend, sink)
		}
	case "session/close":
		AcpHandleSessionClose(incoming.ID, params, state, backend, sink)
	case "session/prompt":
		admission, err := acpRandomID()
		if err != nil {
			sendAcpFrame(sink, AcpInternalError(incoming.ID, err.Error()))
			return
		}
		sendAcpFrame(sink, AcpRunPrompt(incoming.ID, params, admission, state, backend))
	case "session/set_config_option":
		cp := AcpParseSetConfigOptionParams(params)
		state.mu.Lock()
		hosted := state.Session
		state.mu.Unlock()
		if hosted == nil || hosted.AcpSessionID != cp.SessionID {
			sendAcpFrame(sink, ErrorResponse(incoming.ID, INVALID_PARAMS, "Invalid params", map[string]any{"reason": "Unknown ACP session: " + cp.SessionID}))
			return
		}
		hosted.Config.Queue.Lock()
		defer hosted.Config.Queue.Unlock()
		state.mu.Lock()
		live := state.Session == hosted && !state.SessionCloseDone
		state.mu.Unlock()
		if !live {
			sendAcpFrame(sink, AcpInvalidConfig("ACP session is closed or closing").Response(incoming.ID))
			return
		}
		var options []SessionConfigOption
		err := AcpApplyWireConfig(backend, hosted.DaemonActiveSessionID, hosted.Config, cp.ConfigID, cp.Value)
		if err == nil {
			options, err = AcpRefreshWireConfig(backend, hosted.DaemonActiveSessionID, hosted.Config, hosted.Producer, 0)
		}
		if err != nil {
			if wireErr, ok := err.(AcpWireConfigError); ok {
				sendAcpFrame(sink, wireErr.Response(incoming.ID))
			} else {
				sendAcpFrame(sink, AcpInternalError(incoming.ID, err.Error()))
			}
			return
		}
		sendAcpFrame(sink, AcpJSONRPCResponse(incoming.ID, ConfigOptionsValue(options)))
	default:
		sendAcpFrame(sink, ErrorResponse(incoming.ID, METHOD_NOT_FOUND, fmt.Sprintf("\"Method not found\": %s", incoming.Method), map[string]any{"method": incoming.Method}))
	}
}

// AcpDaemonOptions is the daemon startup configuration for ACP transport.
type DaemonAcpOptions struct {
	SocketPath     string
	ActualCwd      string
	ProductVersion string
	CreateCommand  any
	ClientOwned    bool
}

type AcpDaemonOptions = DaemonAcpOptions

// AcpDaemonBinding identifies the daemon worker and durable session hosted by ACP.
type AcpDaemonBinding struct {
	ActiveSessionID, SessionID, Cwd string
	ClientOwned                     bool
	MCPOwnerID                      string
}
type AcpHostedSession struct {
	AcpSessionID, DaemonActiveSessionID string
	Producer                            *AcpUpdateProducer
	Config                              *AcpHostedConfig
	Cancelling                          bool
	StopFailure                         string
	InputPauseKey, InputPauseID         string
	Turn                                *AcpActiveTurn
	AssistantStopReason                 string
	Mapping                             AcpWireMappingState
	ObservedChildren                    map[string]bool
}
type AcpActiveTurn struct {
	AdmissionID    string
	ProducerTurnID uint64
	Cancelled      bool
	Done           chan struct{}
}

// AcpDaemonState owns the one-session-per-connection state machine.
type AcpDaemonState struct {
	mu                                      sync.Mutex
	Binding                                 AcpDaemonBinding
	Session                                 *AcpHostedSession
	SessionNewInFlight                      bool
	SessionCloseDone                        bool
	ClosingSessionID                        string
	CloseDone                               chan struct{}
	CancelDone                              chan struct{}
	ClosedInputPauseID, ClosedInputPauseKey string
	MCPServerNames                          []string
}

func NewAcpDaemonState(binding AcpDaemonBinding) *AcpDaemonState {
	return &AcpDaemonState{Binding: binding}
}

// AcpReserveSessionSlot reserves the single connection slot before async work.

// AcpSessionAdmissionBackend contains the daemon commands involved in hosting a session.
type AcpSessionAdmissionBackend interface {
	ConnectionState(activeSessionID string) (map[string]any, error)
	AvailableModels(activeSessionID string) ([]PickerModelChoice, error)
	ReplaceAcpMcpServers(activeSessionID, ownerID string, servers []core.AcpMcpServerConfig) error
	ClearAcpMcpServers(activeSessionID, ownerID string) error
	RlmChildren(activeSessionID string) ([]map[string]any, error)
	ReleaseInputPause(activeSessionID, pauseID string) error
	DetachSession(activeSessionID string) error
	CompleteOwnedSession(activeSessionID string) error
}

// AcpAdmitSession installs one hosted session after applying its wire MCP list.
// Existing MCP state is cleared first; failed replacement triggers best-effort cleanup.
func AcpAdmitSession(id any, params map[string]any, binding AcpDaemonBinding, history []map[string]any, isLoad bool, state *AcpDaemonState, backend AcpSessionAdmissionBackend, sink AcpFrameSink) bool {
	reserved := false
	if isLoad {
		state.mu.Lock()
		reserved = state.SessionNewInFlight
		state.mu.Unlock()
	}
	if !reserved && !state.AcpReserveSessionSlot() {
		sendAcpFrame(sink, ErrorResponse(id, INTERNAL_ERROR, "Internal error", map[string]any{"details": "beehive ACP mode hosts one session per connection; start another beehive process for a second session"}))
		return false
	}
	servers, err := ResolveAcpMcpServers(asAnySlice(params["mcpServers"]), binding.Cwd)
	if err != nil {
		state.AcpReleaseSessionReservation()
		sendAcpFrame(sink, ErrorResponse(id, INVALID_PARAMS, "Invalid params", map[string]any{"reason": err.Error()}))
		return false
	}
	state.mu.Lock()
	bound := state.Binding
	oldNames := append([]string(nil), state.MCPServerNames...)
	state.mu.Unlock()
	if binding.MCPOwnerID == "" {
		binding.MCPOwnerID = bound.MCPOwnerID
	}
	attached := bound.ActiveSessionID != binding.ActiveSessionID
	admitted := false
	defer func() {
		if !admitted && attached {
			_ = backend.DetachSession(binding.ActiveSessionID)
		}
	}()
	if len(oldNames) > 0 {
		if err = backend.ClearAcpMcpServers(bound.ActiveSessionID, bound.MCPOwnerID); err != nil {
			state.AcpReleaseSessionReservation()
			sendAcpFrame(sink, AcpInternalError(id, err.Error()))
			return false
		}
	}
	modelList, err := backend.AvailableModels(binding.ActiveSessionID)
	if err != nil {
		modelList = nil
	}
	liveState, stateErr := backend.ConnectionState(binding.ActiveSessionID)
	options := []SessionConfigOption{}
	if stateErr == nil {
		options = AcpPickerOptionsFromState(liveState, modelList)
	}
	producer := NewAcpUpdateProducer(binding.SessionID, sink)
	hosted := &AcpHostedSession{AcpSessionID: binding.SessionID, DaemonActiveSessionID: binding.ActiveSessionID, Producer: producer, Config: &AcpHostedConfig{Models: modelList, Published: options}, ObservedChildren: map[string]bool{}}
	if len(servers) > 0 {
		names, e := AcpMcpToolNamesFromConfigs(servers)
		if e != nil {
			state.AcpReleaseSessionReservation()
			sendAcpFrame(sink, ErrorResponse(id, INVALID_PARAMS, "Invalid params", map[string]any{"reason": e.Error()}))
			return false
		}
		_ = names
		state.mu.Lock()
		state.MCPServerNames = make([]string, 0, len(servers))
		for _, server := range servers {
			state.MCPServerNames = append(state.MCPServerNames, server.Name)
		}
		state.mu.Unlock()
	}
	if len(servers) > 0 || len(oldNames) > 0 {
		if err = backend.ReplaceAcpMcpServers(binding.ActiveSessionID, binding.MCPOwnerID, servers); err != nil {
			if backend.ClearAcpMcpServers(binding.ActiveSessionID, binding.MCPOwnerID) == nil {
				state.mu.Lock()
				state.MCPServerNames = nil
				state.mu.Unlock()
			}
			state.AcpReleaseSessionReservation()
			sendAcpFrame(sink, AcpInternalError(id, err.Error()))
			return false
		}
	}
	state.mu.Lock()
	state.MCPServerNames = state.MCPServerNames[:0]
	for _, server := range servers {
		state.MCPServerNames = append(state.MCPServerNames, server.Name)
	}
	state.mu.Unlock()
	result := map[string]any{"configOptions": options}
	if !isLoad {
		result["sessionId"] = binding.SessionID
	}
	if requested, ok := params["cwd"].(string); ok && requested != "" && !AcpSameCwd(requested, binding.Cwd) {
		result["_meta"] = map[string]any{BeehiveMetaNamespace: map[string]any{"cwd": map[string]any{"requested": requested, "actual": binding.Cwd}}}
	}
	for _, update := range AcpHistoryUpdates(history, &hosted.Mapping) {
		_ = producer.Publish(update, 0, BeehiveEvent, nil)
	}
	if !state.AcpAdmitHostedSession(hosted) {
		_ = backend.ClearAcpMcpServers(binding.ActiveSessionID, binding.MCPOwnerID)
		state.AcpReleaseSessionReservation()
		sendAcpFrame(sink, ErrorResponse(id, INTERNAL_ERROR, "Internal error", map[string]any{"details": "session admission was fenced"}))
		return false
	}
	children, err := backend.RlmChildren(binding.ActiveSessionID)
	if err != nil {
		_ = backend.ClearAcpMcpServers(binding.ActiveSessionID, binding.MCPOwnerID)
		state.mu.Lock()
		state.Session = nil
		state.MCPServerNames = nil
		state.mu.Unlock()
		sendAcpFrame(sink, AcpInternalError(id, err.Error()))
		return false
	}
	if attached {
		state.mu.Lock()
		pauseID := state.ClosedInputPauseID
		state.ClosedInputPauseID = ""
		state.ClosedInputPauseKey = ""
		state.mu.Unlock()
		if pauseID != "" {
			_ = backend.ReleaseInputPause(bound.ActiveSessionID, pauseID)
		}
		if bound.ClientOwned {
			_ = backend.CompleteOwnedSession(bound.ActiveSessionID)
		} else {
			_ = backend.DetachSession(bound.ActiveSessionID)
		}
		state.mu.Lock()
		state.Binding = binding
		state.mu.Unlock()
	}
	for _, child := range children {
		childID := strValue(child["id"])
		if childID == "" || hosted.ObservedChildren[childID] {
			continue
		}
		hosted.ObservedChildren[childID] = true
		event := map[string]any{"type": "rlm_child_update", "child": child}
		for _, update := range AcpWireUpdates(event, &hosted.Mapping) {
			_ = producer.Publish(update, 0, BeehiveEvent, nil)
		}
	}
	state.mu.Lock()
	pauseID, pauseKey := hosted.InputPauseID, hosted.InputPauseKey
	state.mu.Unlock()
	if isLoad {
		producer.CommitSessionNewResponse()
	}
	sendAcpFrame(sink, AcpJSONRPCResponse(id, result))
	if pauseID != "" {
		releaseErr := backend.ReleaseInputPause(binding.ActiveSessionID, pauseID)
		state.mu.Lock()
		if releaseErr == nil && state.ClosedInputPauseID == pauseID && state.ClosedInputPauseKey == pauseKey {
			state.ClosedInputPauseID = ""
			state.ClosedInputPauseKey = ""
		}
		if state.Session == hosted && hosted.InputPauseID == pauseID && hosted.InputPauseKey == pauseKey {
			if releaseErr == nil {
				hosted.InputPauseID = ""
				hosted.InputPauseKey = ""
			} else {
				hosted.StopFailure = releaseErr.Error()
			}
		}
		state.mu.Unlock()
	}
	producer.CommitSessionNewResponse()
	admitted = true
	return true
}

func (s *AcpDaemonState) AcpReserveSessionSlot() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Session != nil || s.SessionNewInFlight || s.SessionCloseDone {
		return false
	}
	s.SessionNewInFlight = true
	return true
}

// AcpReleaseSessionReservation clears a failed admission reservation.
func (s *AcpDaemonState) AcpReleaseSessionReservation() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SessionNewInFlight = false
}

// AcpAdmitHostedSession atomically binds a fully initialized session.
func (s *AcpDaemonState) AcpAdmitHostedSession(session *AcpHostedSession) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.SessionNewInFlight || s.SessionCloseDone {
		return false
	}
	if session.DaemonActiveSessionID == s.Binding.ActiveSessionID {
		session.InputPauseID = s.ClosedInputPauseID
		session.InputPauseKey = s.ClosedInputPauseKey
	}
	s.Session = session
	s.SessionNewInFlight = false
	return true
}

// AcpCloseHostedSession fences the connection and detaches its hosted state.
func (s *AcpDaemonState) AcpCloseHostedSession(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Session == nil || s.Session.AcpSessionID != sessionID || s.SessionCloseDone {
		return false
	}
	s.SessionCloseDone = true
	s.ClosingSessionID = sessionID
	s.CloseDone = make(chan struct{})
	return true
}

// AcpDetachClosedSession removes the binding after stop/close work has settled.
func (s *AcpDaemonState) AcpDetachClosedSession(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.AcpDetachClosedSessionLocked(sessionID)
}
func (s *AcpDaemonState) AcpDetachClosedSessionLocked(sessionID string) bool {
	if s.Session == nil || s.Session.AcpSessionID != sessionID || s.ClosingSessionID != sessionID {
		return false
	}
	s.Session = nil
	s.ClosingSessionID = ""
	s.SessionCloseDone = false
	if s.CloseDone != nil {
		close(s.CloseDone)
		s.CloseDone = nil
	}
	return true
}

// AcpAdmitPrompt reserves one active turn and clears previous cancellation state.
func (s *AcpDaemonState) AcpAdmitPrompt(sessionID, admissionID string) bool {
	s.mu.Lock()
	if s.Session == nil || s.Session.AcpSessionID != sessionID || s.SessionCloseDone || s.Session.Cancelling || s.Session.Turn != nil {
		s.mu.Unlock()
		return false
	}
	turn := &AcpActiveTurn{AdmissionID: admissionID, Done: make(chan struct{})}
	if producer := s.Session.Producer; producer != nil {
		turn.ProducerTurnID = producer.BeginPrompt()
	}
	s.Session.Turn = turn
	s.Session.AssistantStopReason = ""
	s.mu.Unlock()
	return true
}

// AcpCancelPrompt marks only the matching prompt, preventing stale cancels.
func (s *AcpDaemonState) AcpCancelPrompt(sessionID, admissionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Session == nil || s.Session.AcpSessionID != sessionID || s.Session.Turn == nil || s.Session.Turn.AdmissionID != admissionID {
		return false
	}
	s.Session.Turn.Cancelled = true
	return true
}

// AcpFinishPrompt releases only the matching turn slot.
func (s *AcpDaemonState) AcpFinishPrompt(admissionID string) bool {
	s.mu.Lock()
	if s.Session == nil || s.Session.Turn == nil || s.Session.Turn.AdmissionID != admissionID {
		s.mu.Unlock()
		return false
	}
	producer := s.Session.Producer
	turnID := s.Session.Turn.ProducerTurnID
	close(s.Session.Turn.Done)
	s.Session.Turn = nil
	s.mu.Unlock()
	if producer != nil {
		producer.FinishPrompt(turnID)
	}
	return true
}

// AcpTurnCancelled treats a missing or replaced turn as cancelled.
func (s *AcpDaemonState) AcpTurnCancelled(admissionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Session == nil || s.Session.Turn == nil || s.Session.Turn.AdmissionID != admissionID || s.Session.Turn.Cancelled
}

// AcpResolveCwd computes an absolute cwd without requiring the path to exist.
func AcpResolveCwd(cwd string) (string, error) { return filepath.Abs(cwd) }
