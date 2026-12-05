package types

import "encoding/json"

type DaemonResponse struct {
	Type      string           `json:"type"`
	ID        *string          `json:"id,omitempty"`
	Command   string           `json:"command"`
	Success   bool             `json:"success"`
	Data      json.RawMessage  `json:"data,omitempty"`
	Error     *string          `json:"error,omitempty"`
	ErrorInfo *DaemonErrorInfo `json:"errorInfo,omitempty"`
	Raw       json.RawMessage  `json:"-"`
}
type DaemonErrorInfo struct {
	Code            string          `json:"code"`
	Issue           json.RawMessage `json:"issue,omitempty"`
	FilePath        *string         `json:"filePath,omitempty"`
	SessionPath     *string         `json:"sessionPath,omitempty"`
	ActiveSessionID *string         `json:"activeSessionId,omitempty"`
	ClientID        *string         `json:"clientId,omitempty"`
	CommandID       *string         `json:"commandId,omitempty"`
	Provider        *string         `json:"provider,omitempty"`
}
type DaemonSavedSessionInfo struct {
	Path              string          `json:"path"`
	ID                string          `json:"id"`
	Cwd               string          `json:"cwd"`
	Name              *string         `json:"name,omitempty"`
	State             json.RawMessage `json:"state,omitempty"`
	ParentSessionPath *string         `json:"parentSessionPath,omitempty"`
	RlmDepth          *uint64         `json:"rlmDepth,omitempty"`
	Created           string          `json:"created"`
	Modified          string          `json:"modified"`
	MessageCount      uint64          `json:"messageCount"`
	FirstMessage      string          `json:"firstMessage"`
	Usage             json.RawMessage `json:"usage,omitempty"`
	Model             json.RawMessage `json:"model,omitempty"`
	Rest              OrderedObject   `json:"-"`
}
type DaemonSessionSnapshot struct {
	ActiveSessionID   string              `json:"activeSessionId"`
	Summary           json.RawMessage     `json:"summary"`
	State             json.RawMessage     `json:"state"`
	Messages          []AgentMessage      `json:"messages"`
	SessionContext    json.RawMessage     `json:"sessionContext,omitempty"`
	SessionTree       json.RawMessage     `json:"sessionTree,omitempty"`
	LastEventSequence DaemonEventSequence `json:"lastEventSequence"`
	LastEventCursor   *DaemonEventCursor  `json:"lastEventCursor,omitempty"`
	Parent            json.RawMessage     `json:"parent,omitempty"`
	Children          json.RawMessage     `json:"children,omitempty"`
	Rest              OrderedObject       `json:"-"`
}
type DaemonRuntimeIdentity struct {
	BuildID        string  `json:"buildId"`
	ExecutablePath string  `json:"executablePath"`
	EntrypointPath *string `json:"entrypointPath,omitempty"`
	LauncherPath   *string `json:"launcherPath,omitempty"`
}
type DaemonClosingReason string
type DaemonSessionClosedReason string
type DaemonPeerTransportTicket struct {
	Purpose          string         `json:"purpose"`
	SocketPath       string         `json:"socketPath"`
	SocketIdentity   SocketIdentity `json:"socketIdentity"`
	WorkerInstanceID string         `json:"workerInstanceId"`
	ActiveSessionID  string         `json:"activeSessionId"`
	GrantID          string         `json:"grantId"`
	Token            string         `json:"token"`
	ExpiresAt        string         `json:"expiresAt"`
}
type SocketIdentity struct {
	Dev uint64 `json:"dev"`
	Ino uint64 `json:"ino"`
}
type SnapshotPurpose string
type DaemonEventEnvelope struct {
	ID              DaemonEventID        `json:"id"`
	Protocol        DaemonProtocolInfo   `json:"protocol"`
	ActiveSessionID *string              `json:"activeSessionId,omitempty"`
	Sequence        *DaemonEventSequence `json:"sequence,omitempty"`
	Cursor          *DaemonEventCursor   `json:"cursor,omitempty"`
	EmittedAt       string               `json:"emittedAt"`
	Event           DaemonOutbound       `json:"event"`
}
type DaemonOutbound struct {
	Type string          `json:"-"`
	Raw  json.RawMessage `json:"-"`
}

const KernelNotRunningMessage = "Kernel is not running"
const (
	DaemonClosingReasonShutdown        DaemonClosingReason       = "shutdown"
	DaemonSessionClosedReasonKilled    DaemonSessionClosedReason = "killed"
	DaemonSessionClosedReasonShutdown  DaemonSessionClosedReason = "shutdown"
	DaemonSessionClosedReasonCompleted DaemonSessionClosedReason = "completed"
	DaemonSessionClosedReasonReplaced  DaemonSessionClosedReason = "replaced"
	SnapshotPurposeAttach              SnapshotPurpose           = "attach"
	SnapshotPurposeReplacement         SnapshotPurpose           = "replacement"
	SnapshotPurposeCatchup             SnapshotPurpose           = "resync"
)
