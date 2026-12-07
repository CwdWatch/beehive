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
	Order                                      AcpCancelOrder
	AcpSessionID, DaemonSessionID, AdmissionID string
	Done                                       <-chan struct{}
}

// AcpCancelTarget selects a stop action for the matching active ACP session.
func AcpCancelTarget(sessionID, activeSessionID, admissionID string, active, closing bool) AcpCancelState {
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

// AcpStopBackend maps the daemon stop protocol without collapsing command ordering.
type AcpStopBackend interface {
	AcquireInputPause(sessionID, leaseKey string) (pauseID string, err error)
	AbortAndClearQueue(sessionID string) error
	CancelOwnedAdmission(sessionID, admissionID string) error
	WaitForIdle(sessionID string) error
	RlmChildren(sessionID string) ([]map[string]any, error)
	CancelRlmChild(sessionID, childID string) error
	ReleaseInputPause(sessionID, pauseID string) error
}

// AcpFrameOrderPrefix admits prompt/close/cancel decisions synchronously in wire order.
func AcpFrameOrderPrefix(method string, id any, params map[string]any, state *AcpDaemonState, admissionID string) AcpOrderedFrame {
	sessionID, _ := params["sessionId"].(string)
	switch method {
	case "session/prompt":
		state.mu.Lock()
		var message string
		if state.Session == nil || state.Session.AcpSessionID != sessionID {
			message = "Unknown ACP session: " + sessionID
		} else if state.SessionCloseDone {
			message = "ACP session is closing: " + sessionID
		} else if state.Session.Cancelling {
			message = "ACP session is cancelling: " + sessionID
		} else if state.Session.StopFailure != "" {
			message = "ACP session stop failed: " + state.Session.StopFailure
		} else if state.Session.Turn != nil {
			message = "A prompt turn is already running for this ACP session"
		}
		state.mu.Unlock()
		if message != "" {
			return AcpOrderedFrame{Order: AcpFrameRefused, ID: id, Message: message, SessionID: sessionID}
		}
		if !state.AcpAdmitPrompt(sessionID, admissionID) {
			return AcpOrderedFrame{Order: AcpFrameRefused, ID: id, Message: "ACP session admission changed", SessionID: sessionID}
		}
		return AcpOrderedFrame{Order: AcpFrameAdmitPrompt, ID: id, Params: params, AdmissionID: admissionID, SessionID: sessionID}
	case "session/close":
		state.mu.Lock()
		closing := state.SessionCloseDone && state.ClosingSessionID == sessionID
		state.mu.Unlock()
		if closing {
			return AcpOrderedFrame{Order: AcpFrameRefused, ID: id, Message: "ACP session is already closing: " + sessionID, SessionID: sessionID}
		}
		if state.AcpCloseHostedSession(sessionID) {
			return AcpOrderedFrame{Order: AcpFrameClose, ID: id, Params: params, SessionID: sessionID}
		}
		return AcpOrderedFrame{Order: AcpFrameRefused, ID: id, Message: "Unknown ACP session: " + sessionID, SessionID: sessionID}
	case "session/cancel":
		if _, ok := params["sessionId"].(string); !ok {
			return AcpOrderedFrame{Order: AcpFrameCancel, ID: id, Params: AcpCancelState{Order: AcpCancelNone}}
		}
		order := AcpArmCancel(state, sessionID)
		return AcpOrderedFrame{Order: AcpFrameCancel, ID: id, Params: order, AdmissionID: order.AdmissionID, SessionID: sessionID}
	default:
		return AcpOrderedFrame{Order: AcpFrameSpawn, ID: id, Params: params}
	}
}

// AcpArmCancel marks only the turn present at the input-order boundary.
func AcpArmCancel(state *AcpDaemonState, sessionID string) AcpCancelState {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.SessionCloseDone {
		return AcpCancelState{Order: AcpCancelWaitForClose, AcpSessionID: sessionID, Done: state.CloseDone}
	}
	hosted := state.Session
	if hosted == nil || hosted.AcpSessionID != sessionID || hosted.Cancelling {
		return AcpCancelState{Order: AcpCancelNone}
	}
	var admission string
	if hosted.Turn != nil {
		hosted.Turn.Cancelled = true
		admission = hosted.Turn.AdmissionID
	} else if hosted.StopFailure == "" {
		return AcpCancelState{Order: AcpCancelNone}
	}
	hosted.Cancelling = true
	state.CancelDone = make(chan struct{})
	return AcpCancelState{Order: AcpCancelArmed, AcpSessionID: hosted.AcpSessionID, DaemonSessionID: hosted.DaemonActiveSessionID, AdmissionID: admission, Done: state.CancelDone}
}

// AcpWaitForSessionClose waits for the close operation admitted earlier in the input stream.
func AcpWaitForSessionClose(state *AcpDaemonState) {
	state.mu.Lock()
	done := state.CloseDone
	state.mu.Unlock()
	if done != nil {
		<-done
	}
}

func AcpRunCancelStop(state *AcpDaemonState, backend AcpStopBackend, sessionID, admissionID string) error {
	state.mu.Lock()
	hosted := state.Session
	if hosted == nil || hosted.AcpSessionID != sessionID {
		state.mu.Unlock()
		return nil
	}
	daemonID := hosted.DaemonActiveSessionID
	if admissionID == "" && hosted.Turn != nil {
		admissionID = hosted.Turn.AdmissionID
	}
	if hosted.InputPauseKey == "" {
		hosted.InputPauseKey = sessionID + "/stop"
	}
	key := hosted.InputPauseKey
	state.mu.Unlock()
	pauseID, err := backend.AcquireInputPause(daemonID, key)
	if err != nil {
		return finishAcpStop(state, sessionID, key, "", err)
	}
	state.mu.Lock()
	if state.Session != nil && state.Session.AcpSessionID == sessionID {
		state.Session.InputPauseID = pauseID
	}
	state.mu.Unlock()
	if err = backend.AbortAndClearQueue(daemonID); err == nil && admissionID != "" {
		_ = backend.CancelOwnedAdmission(daemonID, admissionID)
	}
	if err == nil {
		err = backend.WaitForIdle(daemonID)
	}
	if err == nil {
		var children []map[string]any
		children, err = backend.RlmChildren(daemonID)
		if err == nil {
			var first error
			for _, child := range children {
				childID := strValue(child["id"])
				if e := backend.CancelRlmChild(daemonID, childID); e != nil && first == nil {
					first = e
				}
			}
			err = first
		}
	}
	if err != nil {
		return finishAcpStop(state, sessionID, key, pauseID, err)
	}
	if err = backend.ReleaseInputPause(daemonID, pauseID); err != nil {
		return finishAcpStop(state, sessionID, key, pauseID, err)
	}
	return finishAcpStop(state, sessionID, key, pauseID, nil)
}
func finishAcpStop(state *AcpDaemonState, sessionID, key, pauseID string, err error) error {
	state.mu.Lock()
	defer state.mu.Unlock()
	if hosted := state.Session; hosted != nil && hosted.AcpSessionID == sessionID {
		hosted.Cancelling = false
		if err != nil {
			hosted.StopFailure = err.Error()
		} else {
			hosted.StopFailure = ""
			if hosted.InputPauseKey == key {
				hosted.InputPauseKey = ""
			}
			if hosted.InputPauseID == pauseID {
				hosted.InputPauseID = ""
			}
		}
	}
	done := state.CancelDone
	state.CancelDone = nil
	if done != nil {
		close(done)
	}
	if err == nil && state.ClosingSessionID == sessionID {
		state.AcpDetachClosedSessionLocked(sessionID)
	}
	return err
}
