package types

import (
	"bytes"
	"encoding/json"
	"fmt"
)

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
type PromptInput struct {
	Content               json.RawMessage    `json:"content,omitempty"`
	Images                json.RawMessage    `json:"images,omitempty"`
	StreamingBehavior     *StreamingBehavior `json:"streamingBehavior,omitempty"`
	QueueIfBusy           *bool              `json:"queueIfBusy,omitempty"`
	ExpandPromptTemplates *bool              `json:"expandPromptTemplates,omitempty"`
	Source                json.RawMessage    `json:"source,omitempty"`
	AgentMessageID        *string            `json:"agentMessageId,omitempty"`
	CustomMessage         json.RawMessage    `json:"customMessage,omitempty"`
	QueueKey              *string            `json:"queueKey,omitempty"`
	PrefixMessages        json.RawMessage    `json:"prefixMessages,omitempty"`
	AdmissionID           *string            `json:"admissionId,omitempty"`
	RLMNoticeNonce        *string            `json:"rlmNoticeNonce,omitempty"`
}

func (v *PromptInput) UnmarshalJSON(raw []byte) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	if object == nil {
		return fmt.Errorf("expected prompt input object")
	}
	type alias PromptInput
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	for _, field := range []*json.RawMessage{&value.Content, &value.Images, &value.Source, &value.CustomMessage, &value.PrefixMessages} {
		normalizeOptionalRawMessage(field)
	}
	*v = PromptInput(value)
	return nil
}

func (v PromptInput) MarshalJSON() ([]byte, error) {
	type alias PromptInput
	value := alias(v)
	for _, field := range []*json.RawMessage{&value.Content, &value.Images, &value.Source, &value.CustomMessage, &value.PrefixMessages} {
		normalizeOptionalRawMessage(field)
	}
	return json.Marshal(value)
}

func normalizeOptionalRawMessage(value *json.RawMessage) {
	if bytes.Equal(bytes.TrimSpace(*value), []byte("null")) {
		*value = nil
	}
}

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
