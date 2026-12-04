package types

import "encoding/json"

type PromptSegmentState string
type SessionPromptSegment struct{ Raw json.RawMessage }
type PromptSegmentEdit string
type TranscriptPage struct{ Raw json.RawMessage }
type DaemonCommandEnvelope struct{ Raw json.RawMessage }
type DaemonCommandFrameType string
type DaemonCommandWire struct{ Raw json.RawMessage }
type StreamingBehavior string
type DaemonSessionLifecycle string
type PromptInput struct{ Raw json.RawMessage }
type DaemonCommand struct {
	Type string          `json:"type"`
	Raw  json.RawMessage `json:"-"`
}
type CycleDirection string
type ForkPosition string
type DaemonResponse struct{ Raw json.RawMessage }
type DaemonErrorInfo struct{ Raw json.RawMessage }
type DaemonSavedSessionInfo struct{ Raw json.RawMessage }
type DaemonSessionSnapshot struct{ Raw json.RawMessage }
type DaemonRuntimeIdentity struct{ Raw json.RawMessage }
type DaemonClosingReason string
type DaemonSessionClosedReason string
type DaemonPeerTransportTicket struct{ Raw json.RawMessage }
type SnapshotPurpose string
type DaemonEventEnvelope struct{ Raw json.RawMessage }
type DaemonOutbound struct{ Raw json.RawMessage }
type DaemonWorkerLifecycle string
type DaemonWorkerRosterOutbound struct{ Raw json.RawMessage }
type DaemonWorkerFrameHeader struct{ Raw json.RawMessage }
type PayloadEncoding string
type DaemonWorkerPeerGrant struct{ Raw json.RawMessage }
type DaemonPeerCommand struct{ Raw json.RawMessage }
type DaemonWorkerCommand struct{ Raw json.RawMessage }
type DurableDaemonCreateCommand struct{ Raw json.RawMessage }
type DaemonWorkerDescriptor struct{ Raw json.RawMessage }
