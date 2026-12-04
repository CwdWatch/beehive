package types

const (
	DaemonProtocolName           = "beehive.daemon"
	DaemonProtocolVersion uint64 = 7
	DaemonSchemaRevision  uint64 = 30
	DaemonSchemaID               = "protocol-7-schema-30-8e4b17c2a9f5"
)

type DaemonClientID = string
type DaemonCommandID = string
type DaemonEventID = string
type DaemonEventSequence = uint64
type DaemonClientCapability = string
type DaemonServerCapability = string
type DaemonProtocolInfo struct {
	Name    string `json:"name"`
	Version uint64 `json:"version"`
}
type DaemonEventCursor struct {
	Generation string `json:"generation"`
	Sequence   uint64 `json:"sequence"`
}
type DaemonResumeCursor struct {
	ActiveSessionID *string `json:"activeSessionId,omitempty"`
	Generation      *string `json:"generation,omitempty"`
	Sequence        *uint64 `json:"sequence,omitempty"`
	EventSequence   *uint64 `json:"eventSequence,omitempty"`
}
type DaemonReplayStatus string

const (
	DaemonReplayStatusComplete    DaemonReplayStatus = "complete"
	DaemonReplayStatusPartial     DaemonReplayStatus = "partial"
	DaemonReplayStatusUnavailable DaemonReplayStatus = "unavailable"
)

type DaemonReplayInfo struct {
	Status       DaemonReplayStatus `json:"status"`
	FromSequence *uint64            `json:"fromSequence,omitempty"`
	ToSequence   uint64             `json:"toSequence"`
	FromCursor   *DaemonEventCursor `json:"fromCursor,omitempty"`
	ToCursor     *DaemonEventCursor `json:"toCursor,omitempty"`
	Reason       *string            `json:"reason,omitempty"`
}
type DaemonEventMeta struct {
	ID              string             `json:"id"`
	Protocol        DaemonProtocolInfo `json:"protocol"`
	ActiveSessionID *string            `json:"activeSessionId,omitempty"`
	Sequence        *uint64            `json:"sequence,omitempty"`
	Cursor          *DaemonEventCursor `json:"cursor,omitempty"`
	EmittedAt       string             `json:"emittedAt"`
	Replayed        *bool              `json:"replayed,omitempty"`
}
