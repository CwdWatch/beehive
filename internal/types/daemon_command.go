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

const (
	PromptSegmentStateDefault         PromptSegmentState     = "default"
	PromptSegmentStateModified        PromptSegmentState     = "modified"
	PromptSegmentStateRemoved         PromptSegmentState     = "removed"
	PromptSegmentStateAdded           PromptSegmentState     = "added"
	StreamingBehaviorSteer            StreamingBehavior      = "steer"
	StreamingBehaviorFollowUp         StreamingBehavior      = "followUp"
	DaemonSessionLifecycleResident    DaemonSessionLifecycle = "resident"
	DaemonSessionLifecycleClientOwned DaemonSessionLifecycle = "client_owned"
	CycleDirectionForward             CycleDirection         = "forward"
	CycleDirectionBackward            CycleDirection         = "backward"
	ForkPositionBefore                ForkPosition           = "before"
	ForkPositionAt                    ForkPosition           = "at"
)
