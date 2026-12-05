package types

import "encoding/json"

type DaemonResponse struct{ Raw json.RawMessage }
type DaemonErrorInfo struct{ Raw json.RawMessage }
type DaemonSavedSessionInfo struct{ Raw json.RawMessage }
type DaemonSessionSnapshot struct{ Raw json.RawMessage }
type DaemonRuntimeIdentity struct{ Raw json.RawMessage }
type DaemonClosingReason string
type DaemonSessionClosedReason string
type DaemonPeerTransportTicket struct{ Raw json.RawMessage }
type SocketIdentity struct {
	Dev uint64 `json:"dev"`
	Ino uint64 `json:"ino"`
}
type SnapshotPurpose string
type DaemonEventEnvelope struct{ Raw json.RawMessage }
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
