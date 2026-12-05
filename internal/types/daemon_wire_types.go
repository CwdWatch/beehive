package types

import "encoding/json"

type PromptSegmentState string
type SessionPromptSegment struct{ Raw json.RawMessage }
type PromptSegmentEdit string
type TranscriptPage struct{ Raw json.RawMessage }
type DaemonCommandEnvelope struct {
	Type     DaemonCommandFrameType `json:"type"`
	ID       DaemonCommandID        `json:"id"`
	Protocol DaemonProtocolInfo     `json:"protocol"`
	ClientID *DaemonClientID        `json:"clientId,omitempty"`
	Command  *DaemonCommand         `json:"command"`
	Raw      json.RawMessage        `json:"-"`
}
type DaemonCommandFrameType string

const DaemonCommandFrameTypeCommand DaemonCommandFrameType = "command"

type DaemonCommandWire struct {
	Command  *DaemonCommand
	Envelope *DaemonCommandEnvelope
	Raw      json.RawMessage `json:"-"`
}
type StreamingBehavior string
type DaemonSessionLifecycle string
type PromptInput struct{ Raw json.RawMessage }
type DaemonCommand struct {
	Type string          `json:"-"`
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
type DaemonOutbound struct {
	Type string          `json:"-"`
	Raw  json.RawMessage `json:"-"`
}
type DaemonWorkerLifecycle string
type DaemonWorkerRosterOutbound struct {
	Type string          `json:"-"`
	Raw  json.RawMessage `json:"-"`
}
type DaemonWorkerFrameHeader struct {
	Kind string          `json:"-"`
	Raw  json.RawMessage `json:"-"`
}
type PayloadEncoding string
type DaemonWorkerPeerGrant struct{ Raw json.RawMessage }
type DaemonPeerCommand struct {
	Type             string          `json:"-"`
	ID               *string         `json:"-"`
	GrantID          string          `json:"-"`
	Token            string          `json:"-"`
	WorkerInstanceID string          `json:"-"`
	Purpose          string          `json:"-"`
	Raw              json.RawMessage `json:"-"`
}
type DaemonWorkerCommand struct {
	Type string          `json:"-"`
	Raw  json.RawMessage `json:"-"`
}
type DurableDaemonCreateCommand struct{ Raw json.RawMessage }
type DaemonWorkerDescriptor struct{ Raw json.RawMessage }
