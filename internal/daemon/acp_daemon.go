package daemon

import (
	"fmt"
	"path/filepath"
	"sync"
)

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

// AcpDaemonOptions is the daemon startup configuration for ACP transport.
type AcpDaemonOptions struct {
	SocketPath     string
	ActualCwd      string
	ProductVersion string
	CreateCommand  any
}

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
	AdmissionID string
	Cancelled   bool
}

// AcpDaemonState owns the one-session-per-connection state machine.
type AcpDaemonState struct {
	mu                                      sync.Mutex
	Binding                                 AcpDaemonBinding
	Session                                 *AcpHostedSession
	SessionNewInFlight                      bool
	SessionCloseDone                        bool
	ClosingSessionID                        string
	ClosedInputPauseID, ClosedInputPauseKey string
	MCPServerNames                          []string
}

func NewAcpDaemonState(binding AcpDaemonBinding) *AcpDaemonState {
	return &AcpDaemonState{Binding: binding}
}

// AcpReserveSessionSlot reserves the single connection slot before async work.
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
	s.Session = session
	s.SessionNewInFlight = false
	return true
}

// AcpCloseHostedSession fences the connection and detaches its hosted state.
func (s *AcpDaemonState) AcpCloseHostedSession(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Session == nil || s.Session.AcpSessionID != sessionID {
		return false
	}
	s.SessionCloseDone = true
	s.ClosingSessionID = sessionID
	return true
}

// AcpDetachClosedSession removes the binding after stop/close work has settled.
func (s *AcpDaemonState) AcpDetachClosedSession(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Session == nil || s.Session.AcpSessionID != sessionID || s.ClosingSessionID != sessionID {
		return false
	}
	s.Session = nil
	s.ClosingSessionID = ""
	return true
}

// AcpAdmitPrompt reserves one active turn and clears previous cancellation state.
func (s *AcpDaemonState) AcpAdmitPrompt(sessionID, admissionID string) bool {
	s.mu.Lock()
	if s.Session == nil || s.Session.AcpSessionID != sessionID || s.Session.Cancelling || s.Session.Turn != nil {
		s.mu.Unlock()
		return false
	}
	producer := s.Session.Producer
	s.Session.Turn = &AcpActiveTurn{AdmissionID: admissionID}
	s.Session.AssistantStopReason = ""
	s.mu.Unlock()
	if producer != nil {
		producer.BeginPrompt()
	}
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
	s.Session.Turn = nil
	s.mu.Unlock()
	if producer != nil {
		producer.FinishPrompt(producer.ActivePromptTurn())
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
