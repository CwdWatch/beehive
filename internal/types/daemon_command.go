package types

import "encoding/json"

type PromptSegmentState string
type SessionPromptSegment struct {
	Name  string             `json:"name"`
	Body  string             `json:"body"`
	State PromptSegmentState `json:"state"`
}
type PromptSegmentEdit struct {
	Op   string `json:"-"`
	Name string `json:"-"`
	Body string `json:"-"`
}
type TranscriptPage struct {
	From   string  `json:"-"`
	Before *string `json:"-"`
	After  *string `json:"-"`
	Until  *string `json:"-"`
	Limit  uint64  `json:"-"`
}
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
