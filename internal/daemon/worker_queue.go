package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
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

// PromptImage is a prompt attachment; Type is empty for images, otherwise "audio" or "file".
type PromptImage struct {
	Type     string `json:"type,omitempty"`
	Data     string `json:"data"`
	MIMEType string `json:"mimeType"`
	Name     string `json:"name,omitempty"`
}

type QueuedItem struct {
	Message             string
	Priority            QueuePriority
	Preview             *string
	CustomMessage       json.RawMessage
	AgentMessage        *string
	QueueKey            *string
	AdmissionID         *string
	InputID             string
	InputIDs            []string
	reminderIDs         []string // For explicit clear only; delivering a reminder does not consume inputs.
	parkedRows          []parkedTurnRow
	QueueVisible        bool
	Policy              TurnPolicy
	ForcedBatch         bool
	SkipPromptTemplates bool
	Images              []PromptImage
	Done                chan TurnSettle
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

const (
	AutonomousQueueKey        = "autonomous"
	InboxArrivalQueueKey      = "inbox:arrival"
	InboxReminderQueueKey     = "inbox:reminder"
	InboxLowPiggybackQueueKey = "inbox:low-piggyback"
)

// TakeHeldLowNotice attaches a low-only inbox count to unrelated work without consuming mail.
func TakeHeldLowNotice(inbox *core.SessionInbox, policy TurnPolicy, mailbox *core.Mailbox) *QueuedItem {
	if inbox == nil {
		return nil
	}
	messages := undeliveredInboxMessages(mailbox, inbox.WaitingMessages())
	if len(messages) == 0 || core.EffectiveInboxPriority(messages) != core.InboxPriorityLow {
		return nil
	}
	preview, text := core.ArrivalNotice(messages, len(messages))
	text = core.AppendInboxPriorityDetails(text, messages)
	row, _ := json.Marshal(core.CreateInboxNoticeRow(text, types.InboxNoticeClassArrival, uint64(time.Now().UnixMilli())))
	return &QueuedItem{InputIDs: inboxMailboxIDs(mailbox, messages), Message: text, Priority: PriorityBackground, Preview: &preview, CustomMessage: row, QueueKey: inboxStringPtr(InboxLowPiggybackQueueKey), Policy: policy}
}

// QueuedBashCompletionNotices counts pending completion rows across both lanes.
func QueuedBashCompletionNotices(coreState *SessionCore) int {
	if coreState == nil {
		return 0
	}
	count := 0
	for _, lane := range [][]QueuedItem{coreState.steeringItems(), coreState.followUpItems()} {
		for _, item := range lane {
			var row struct {
				CustomType string `json:"customType"`
			}
			if json.Unmarshal(item.CustomMessage, &row) == nil && row.CustomType == core.ASYNC_BASH_COMPLETION_CUSTOM_TYPE {
				count++
			}
		}
	}
	return count
}

type TurnSettleKind uint8

const (
	TurnCompleted TurnSettleKind = iota
	TurnAborted
	TurnWithdrawn
	TurnFailed
)

type TurnSettle struct {
	Kind         TurnSettleKind
	Text         string
	acceptedRows int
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
	SideQuestionSettleTimeout   = 3 * time.Second
	AbortedTurnSettleError      = "No response produced."
	PromptAbortedBeforeDelivery = "Prompt aborted before delivery."
	QueuedPromptDeleted         = "Queued prompt was deleted before delivery."
	QueuedInputSuspended        = "Cannot admit a session action while queued session input is suspended."
)

func parsePromptImages(payload json.RawMessage) []PromptImage {
	var input struct {
		Images []struct {
			Type     string  `json:"type"`
			Data     *string `json:"data"`
			MIMEType *string `json:"mimeType"`
			Name     string  `json:"name"`
		} `json:"images"`
	}
	if json.Unmarshal(payload, &input) != nil {
		return nil
	}
	images := make([]PromptImage, 0, len(input.Images))
	for _, image := range input.Images {
		if image.Data == nil || image.MIMEType == nil {
			continue
		}
		switch image.Type {
		case "image":
			images = append(images, PromptImage{Data: *image.Data, MIMEType: *image.MIMEType})
		case "audio":
			images = append(images, PromptImage{Type: "audio", Data: *image.Data, MIMEType: *image.MIMEType})
		case "file":
			images = append(images, PromptImage{Type: "file", Data: *image.Data, MIMEType: *image.MIMEType, Name: image.Name})
		}
	}
	return images
}

func parseCustomMessage(value json.RawMessage) (json.RawMessage, error) {
	value = bytes.TrimSpace(value)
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
	if err := types.ValidateSerdeJSONNumbers(value); err != nil {
		return nil, err
	}
	return types.NormalizeSerdeJSONValue(value)
}

func gatherDeliveryBatch(core *SessionCore, lane Lane) []QueuedItem {
	items := core.steeringItems()
	mode := core.SteeringMode
	if lane == LaneFollowUp {
		items = core.followUpItems()
		mode = core.FollowUpMode
	}
	if len(items) == 0 {
		return nil
	}
	defer func() { core.setQueue(lane, items) }()
	first := items[0]
	forced := lane == LaneSteering && core.ForcedAllSteering && first.ForcedBatch
	core.TurnCancelled = false
	core.TurnCompleted = false
	if lane == LaneSteering && core.ForcedAllSteering && !forced {
		armed := false
		for _, item := range items {
			if item.ForcedBatch {
				armed = true
				break
			}
		}
		if !armed {
			core.ForcedAllSteering = false
		}
	}
	batchable := len(first.CustomMessage) == 0 && first.Policy != TurnDirect && parsePromptSessionCommand(first.Message) == nil
	batch := []QueuedItem{first}
	items = items[1:]
	if !batchable || (!forced && mode != "all") {
		return batch
	}
	for len(items) > 0 {
		next := items[0]
		if next.Policy != first.Policy || next.SkipPromptTemplates != first.SkipPromptTemplates || len(next.CustomMessage) > 0 || (forced && !next.ForcedBatch) || parsePromptSessionCommand(next.Message) != nil {
			break
		}
		batch = append(batch, next)
		items = items[1:]
	}
	return batch
}

func queueLaneRecords(items []QueuedItem) []WorkerQueueItemRecord {
	records := make([]WorkerQueueItemRecord, 0, len(items))
	for _, item := range items {
		images := make([]json.RawMessage, 0, len(item.Images))
		for _, image := range item.Images {
			encoded, err := json.Marshal(image)
			if err == nil {
				images = append(images, encoded)
			}
		}
		records = append(records, WorkerQueueItemRecord{
			InputID: item.InputID, InputIDs: append([]string(nil), item.InputIDs...), Message: item.Message, Priority: mustMarshalPriority(item.Priority),
			Preview: cloneString(item.Preview), CustomMessage: cloneRaw(item.CustomMessage),
			QueueKey: cloneString(item.QueueKey), QueueVisible: item.QueueVisible,
			Policy: item.Policy.JournalValue(), ForcedBatch: item.ForcedBatch, Images: images, SkipPromptTemplates: item.SkipPromptTemplates,
		})
	}
	return records
}

func mustMarshalPriority(priority QueuePriority) json.RawMessage {
	data, _ := priority.MarshalJSON()
	return data
}

func cloneRaw(data json.RawMessage) json.RawMessage {
	if data == nil {
		return nil
	}
	return append(json.RawMessage(nil), data...)
}

func queueItemFromRecord(record WorkerQueueItemRecord) QueuedItem {
	if string(record.CustomMessage) == "null" {
		record.CustomMessage = nil
	}
	priority := PriorityHuman
	hasPriority := len(record.Priority) != 0 && string(record.Priority) != "null"
	if hasPriority {
		_ = json.Unmarshal(record.Priority, &priority)
	}
	if len(record.CustomMessage) != 0 && string(record.CustomMessage) != "null" && !hasPriority {
		priority = PriorityBackground
	}
	policy := TurnQueued
	if record.Policy == "injected" {
		policy = TurnInjected
	} else if record.Policy == "direct" {
		policy = TurnDirect
	}
	var agentMessage *string
	if len(record.CustomMessage) != 0 {
		var marker struct {
			CustomType string `json:"customType"`
			Details    struct {
				Message *string `json:"message"`
			} `json:"details"`
		}
		if json.Unmarshal(record.CustomMessage, &marker) == nil && marker.CustomType == "agent_message" {
			agentMessage = cloneString(marker.Details.Message)
		}
	}
	images := make([]PromptImage, 0, len(record.Images))
	for _, raw := range record.Images {
		var image PromptImage
		if json.Unmarshal(raw, &image) == nil {
			images = append(images, image)
		}
	}
	return QueuedItem{InputID: record.InputID, InputIDs: append([]string(nil), record.InputIDs...), Message: record.Message, Priority: priority, Preview: cloneString(record.Preview), CustomMessage: cloneRaw(record.CustomMessage), AgentMessage: agentMessage, QueueKey: cloneString(record.QueueKey), QueueVisible: record.QueueVisible, Policy: policy, ForcedBatch: record.ForcedBatch, Images: images, SkipPromptTemplates: record.SkipPromptTemplates}
}

// RestoreQueueSnapshot returns parked lanes and their suspension bit for one session.
func restoreQueueSnapshot(journal *WorkerRecoveryJournal, activeSessionID string) ([]QueuedItem, []QueuedItem, bool, error) {
	snapshots, err := journal.ReadQueueSnapshots()
	if err != nil {
		return nil, nil, false, fmt.Errorf("read queue snapshots: %w", err)
	}
	snapshot, ok := snapshots[activeSessionID]
	if !ok {
		return []QueuedItem{}, []QueuedItem{}, false, nil
	}
	convert := func(records []WorkerQueueItemRecord) []QueuedItem {
		items := make([]QueuedItem, 0, len(records))
		for _, record := range records {
			items = append(items, queueItemFromRecord(record))
		}
		return items
	}
	return convert(snapshot.Steering), convert(snapshot.FollowUp), snapshot.Suspended, nil
}
