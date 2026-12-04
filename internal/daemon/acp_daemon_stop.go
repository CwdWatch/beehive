package daemon

// AcpFrameOrder records a decoded ACP input's ordered action.
type AcpFrameOrder uint8

const (
	AcpFrameSpawn AcpFrameOrder = iota
	AcpFrameAdmitPrompt
	AcpFrameRefused
	AcpFrameClose
	AcpFrameCancel
)

type AcpOrderedFrame struct {
	Order       AcpFrameOrder
	ID          any
	Params      any
	AdmissionID string
	Message     string
	SessionID   string
}
type AcpCancelOrder uint8

const (
	AcpCancelNone AcpCancelOrder = iota
	AcpCancelArmed
	AcpCancelWaitForClose
)

type AcpCancelState struct {
	Order           AcpCancelOrder
	AcpSessionID    string
	DaemonSessionID string
	AdmissionID     string
}

// AcpCancelTarget selects whether a cancel targets the current prompt, waits
// for a matching session close, or has no work to stop.
func AcpCancelTarget(sessionID, activeSessionID, admissionID string, active bool, closing bool) AcpCancelState {
	if sessionID == "" || sessionID != activeSessionID {
		return AcpCancelState{Order: AcpCancelNone}
	}
	if closing {
		return AcpCancelState{Order: AcpCancelWaitForClose, AcpSessionID: sessionID}
	}
	if !active {
		return AcpCancelState{Order: AcpCancelNone, AcpSessionID: sessionID}
	}
	return AcpCancelState{Order: AcpCancelArmed, AcpSessionID: sessionID, AdmissionID: admissionID}
}

// AcpStopBackend exposes ordered worker stop operations required by cancel/close.
type AcpStopBackend interface {
	AcquireInputPause(sessionID string) (key, pauseID string, err error)
	StopSessionWork(sessionID string) error
	CancelOutstandingChildren(sessionID string) error
	CancelOwnedAdmission(sessionID, admissionID string) error
	ReleaseInputPause(sessionID, key, pauseID string) error
	WaitSessionClose(sessionID string) error
}

// AcpFrameOrderPrefix preserves input order while admitting prompt, close and cancel.
func AcpFrameOrderPrefix(method string, id any, params map[string]any, state *AcpDaemonState, admissionID string) AcpOrderedFrame {
	sessionID, _ := params["sessionId"].(string)
	switch method {
	case "session/prompt":
		if state.AcpAdmitPrompt(sessionID, admissionID) {
			return AcpOrderedFrame{Order: AcpFrameAdmitPrompt, ID: id, Params: params, AdmissionID: admissionID, SessionID: sessionID}
		}
		return AcpOrderedFrame{Order: AcpFrameRefused, ID: id, Message: "ACP session is busy, closing, or unknown", SessionID: sessionID}
	case "session/close":
		if state.AcpCloseHostedSession(sessionID) {
			return AcpOrderedFrame{Order: AcpFrameClose, ID: id, Params: params, SessionID: sessionID}
		}
		return AcpOrderedFrame{Order: AcpFrameRefused, ID: id, Message: "Unknown ACP session", SessionID: sessionID}
	case "session/cancel":
		state.mu.Lock()
		daemonID := ""
		active := false
		closing := state.SessionCloseDone
		if state.Session != nil && state.Session.AcpSessionID == sessionID {
			daemonID = state.Session.DaemonActiveSessionID
			active = state.Session.Turn != nil
		}
		state.mu.Unlock()
		order := AcpCancelTarget(sessionID, sessionID, admissionID, active, closing)
		order.DaemonSessionID = daemonID
		if order.Order == AcpCancelArmed {
			state.AcpCancelPrompt(sessionID, admissionID)
		}
		return AcpOrderedFrame{Order: AcpFrameCancel, ID: id, Params: order, AdmissionID: admissionID, SessionID: sessionID}
	default:
		return AcpOrderedFrame{Order: AcpFrameSpawn, ID: id, Params: params}
	}
}

// AcpRunCancelStop performs the stop sequence in frame-admission order and
// releases the input-pause lease on every exit path.
func AcpRunCancelStop(state *AcpDaemonState, backend AcpStopBackend, sessionID, admissionID string) error {
	state.mu.Lock()
	hosted := state.Session
	if hosted == nil || hosted.AcpSessionID != sessionID {
		state.mu.Unlock()
		return nil
	}
	hosted.Cancelling = true
	daemonID := hosted.DaemonActiveSessionID
	state.mu.Unlock()
	key, pauseID, err := backend.AcquireInputPause(daemonID)
	if err != nil {
		return err
	}
	state.mu.Lock()
	if state.Session != nil && state.Session.AcpSessionID == sessionID {
		state.Session.InputPauseKey = key
		state.Session.InputPauseID = pauseID
	}
	state.mu.Unlock()
	stopErr := backend.StopSessionWork(daemonID)
	childErr := backend.CancelOutstandingChildren(daemonID)
	if admissionID != "" {
		if e := backend.CancelOwnedAdmission(daemonID, admissionID); stopErr == nil {
			stopErr = e
		}
	}
	if stopErr == nil {
		stopErr = childErr
	}
	if stopErr == nil {
		stopErr = backend.WaitSessionClose(sessionID)
	}
	releaseErr := backend.ReleaseInputPause(daemonID, key, pauseID)
	state.mu.Lock()
	if state.Session != nil && state.Session.AcpSessionID == sessionID {
		state.Session.Cancelling = false
		state.Session.InputPauseKey = ""
		state.Session.InputPauseID = ""
	}
	state.mu.Unlock()
	if stopErr != nil {
		return stopErr
	}
	if releaseErr != nil {
		return releaseErr
	}
	state.AcpDetachClosedSession(sessionID)
	return nil
}
