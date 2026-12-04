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
