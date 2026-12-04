package daemon

import (
	"encoding/json"
	"fmt"
)

type Lane uint8

const (
	LaneSteering Lane = iota
	LaneFollowUp
)

func (l Lane) String() string {
	if l == LaneFollowUp {
		return "follow_up"
	}
	return "steering"
}

type TurnPolicy uint8

const (
	TurnQueued TurnPolicy = iota
	TurnInjected
	TurnDirect
)

func (p TurnPolicy) JournalValue() string {
	switch p {
	case TurnInjected:
		return "injected"
	case TurnDirect:
		return "direct"
	default:
		return "queued"
	}
}
func restoredTurnPolicy(payload json.RawMessage) TurnPolicy {
	var obj struct {
		ExecutionPolicy struct {
			NextTurnContextTiming string `json:"nextTurnContextTiming"`
		} `json:"executionPolicy"`
	}
	if json.Unmarshal(payload, &obj) == nil && obj.ExecutionPolicy.NextTurnContextTiming == "preparation" {
		return TurnDirect
	}
	return TurnQueued
}

type QueuePriority uint8

const (
	PriorityBackground QueuePriority = iota
	PriorityHuman
	PriorityPinned
)

func (p QueuePriority) rank() uint8 { return uint8(p) }
func (p QueuePriority) MarshalJSON() ([]byte, error) {
	switch p {
	case PriorityHuman:
		return []byte(`"human"`), nil
	case PriorityPinned:
		return []byte(`"pinned"`), nil
	default:
		return []byte(`"background"`), nil
	}
}
func (p *QueuePriority) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	switch value {
	case "human":
		*p = PriorityHuman
	case "pinned":
		*p = PriorityPinned
	default:
		*p = PriorityBackground
	}
	return nil
}

type PromptImage struct {
	Data     string `json:"data"`
	MIMEType string `json:"mimeType"`
}

type QueuedItem struct {
	Message       string
	Priority      QueuePriority
	Preview       *string
	CustomMessage json.RawMessage
	AgentMessage  *string
	QueueKey      *string
	AdmissionID   *string
	QueueVisible  bool
	Policy        TurnPolicy
	ForcedBatch   bool
	Images        []PromptImage
	Done          chan TurnSettle
}

// EnqueuePriority inserts ahead of only the lower-priority suffix, preserving FIFO ties.
func EnqueuePriority(queue []QueuedItem, item QueuedItem) []QueuedItem {
	index := len(queue)
	for index > 0 && queue[index-1].Priority.rank() < item.Priority.rank() {
		index--
	}
	queue = append(queue, QueuedItem{})
	copy(queue[index+1:], queue[index:])
	queue[index] = item
	return queue
}

type TurnSettleKind uint8

const (
	TurnCompleted TurnSettleKind = iota
	TurnAborted
	TurnWithdrawn
	TurnFailed
)

type TurnSettle struct {
	Kind TurnSettleKind
	Text string
}

func (s TurnSettle) WireError() (string, bool) {
	switch s.Kind {
	case TurnCompleted:
		return "", false
	case TurnAborted:
		return "No response produced.", true
	case TurnWithdrawn, TurnFailed:
		return s.Text, true
	default:
		return fmt.Sprint(s.Kind), true
	}
}

const (
	AbortedTurnSettleError      = "No response produced."
	PromptAbortedBeforeDelivery = "Prompt aborted before delivery."
	QueuedPromptDeleted         = "Queued prompt was deleted before delivery."
	QueuedInputSuspended        = "Cannot admit a session action while queued session input is suspended."
)

func parsePromptImages(payload json.RawMessage) []PromptImage {
	var input struct {
		Images []struct {
			Type     string `json:"type"`
			Data     string `json:"data"`
			MIMEType string `json:"mimeType"`
		} `json:"images"`
	}
	if json.Unmarshal(payload, &input) != nil {
		return nil
	}
	images := make([]PromptImage, 0, len(input.Images))
	for _, image := range input.Images {
		if image.Type == "image" && image.Data != "" && image.MIMEType != "" {
			images = append(images, PromptImage{Data: image.Data, MIMEType: image.MIMEType})
		}
	}
	return images
}

func parseCustomMessage(value json.RawMessage) (json.RawMessage, error) {
	if len(value) == 0 || string(value) == "null" {
		return nil, nil
	}
	var message struct {
		Role       string `json:"role"`
		CustomType string `json:"customType"`
	}
	if json.Unmarshal(value, &message) != nil || message.Role != "custom" || message.CustomType == "" {
		return nil, fmt.Errorf("Invalid customMessage: expected a custom message object with a customType")
	}
	return append(json.RawMessage(nil), value...), nil
}

func gatherDeliveryBatch(core *SessionCore, lane Lane) []QueuedItem {
	items := &core.Steering
	mode := core.SteeringMode
	if lane == LaneFollowUp {
		items = &core.FollowUp
		mode = core.FollowUpMode
	}
	if len(*items) == 0 {
		return nil
	}
	first := (*items)[0]
	forced := lane == LaneSteering && core.ForcedAllSteering && first.ForcedBatch
	core.TurnCancelled = false
	core.TurnCompleted = false
	if lane == LaneSteering && core.ForcedAllSteering && !forced {
		armed := false
		for _, item := range *items {
			if item.ForcedBatch {
				armed = true
				break
			}
		}
		if !armed {
			core.ForcedAllSteering = false
		}
	}
	batchable := len(first.CustomMessage) == 0 && first.Policy != TurnDirect
	batch := []QueuedItem{first}
	*items = (*items)[1:]
	if !batchable || (!forced && mode != "all") {
		return batch
	}
	for len(*items) > 0 {
		next := (*items)[0]
		if next.Policy != first.Policy || len(next.CustomMessage) > 0 || (forced && !next.ForcedBatch) {
			break
		}
		batch = append(batch, next)
		*items = (*items)[1:]
	}
	return batch
}
