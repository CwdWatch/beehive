package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/types"
)

const (
	InboxReadRequestType      = "rlm.inbox.read"
	InboxCountRequestType     = "rlm.inbox.count"
	InboxJournalFile          = "inbox.jsonl"
	InboxClassBashDone        = "bash-done"
	InboxClassTaskDone        = "task-done"
	InboxClassFactoryProgress = "factory-progress"
	InboxClassAgentMessage    = "agent-message"
	InboxClassChildExited     = "child-exited"
	InboxClassChildFailed     = "child-failed"
	InboxClassHeartbeat       = "heartbeat"
)

type InboxMessage struct {
	// MailboxID identifies the durable input without exposing it in inbox.read output.
	MailboxID    string  `json:"-"`
	ID           string  `json:"id"`
	Class        string  `json:"class"`
	ArrivedAtMS  uint64  `json:"arrivedAtMs"`
	Sender       *string `json:"sender,omitempty"`
	Text         string  `json:"text"`
	Meta         any     `json:"meta"`
	metaRaw      json.RawMessage
	metaSnapshot []byte
}
type InboxNotice struct {
	// MailboxID links a notice to its durable input.
	MailboxID    string `json:"-"`
	Class        string
	Sender       *string
	Text         string
	Meta         any
	metaRaw      json.RawMessage
	metaSnapshot []byte
}
type InboxPriority uint8

const (
	InboxPriorityLow InboxPriority = iota
	InboxPriorityDefault
	InboxPriorityMedium
	InboxPriorityHigh
)

func InboxClassForCustomType(customType string) (string, bool) {
	switch customType {
	case ASYNC_BASH_COMPLETION_CUSTOM_TYPE:
		return InboxClassBashDone, true
	case FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE:
		return InboxClassFactoryProgress, true
	default:
		return "", false
	}
}

func InboxNoticeFields(notice KernelNotice) (InboxNotice, bool) {
	class, ok := InboxClassForCustomType(notice.Row.CustomType)
	if !ok || len(notice.Row.Content.Blocks) != 0 {
		return InboxNotice{}, false
	}
	var meta any
	if len(notice.Row.Details) != 0 {
		decoder := json.NewDecoder(bytes.NewReader(notice.Row.Details))
		decoder.UseNumber()
		_ = decoder.Decode(&meta)
	}
	fields, _ := meta.(map[string]any)
	if class == InboxClassBashDone && fields["task"] == true {
		class = InboxClassTaskDone
	}
	if class == InboxClassBashDone {
		if number, ok := fields["exitCode"].(json.Number); ok {
			if code, err := number.Int64(); err == nil {
				if code == 0 {
					fields["exitClass"] = "success"
				} else {
					fields["exitClass"] = "failure"
				}
			}
		}
	}
	senderKey := "command"
	if class == InboxClassFactoryProgress {
		senderKey = "runId"
	}
	var sender *string
	if value, ok := fields[senderKey].(string); ok {
		sender = &value
	}
	return InboxNotice{Class: class, Sender: sender, Text: notice.Row.Content.Text, Meta: meta}, true
}

func ChildStatusNoticeFields(custom any) (InboxNotice, bool) {
	var row map[string]any
	encoded, err := json.Marshal(custom)
	if err != nil {
		return InboxNotice{}, false
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if decoder.Decode(&row) != nil {
		return InboxNotice{}, false
	}
	class := ""
	switch row["customType"] {
	case RlmChildTerminalNoticeCustomType:
		class = InboxClassChildExited
	case RlmChildFailureCustomType:
		class = InboxClassChildFailed
	default:
		return InboxNotice{}, false
	}
	text, ok := row["content"].(string)
	if !ok {
		return InboxNotice{}, false
	}
	var sender *string
	if details, ok := row["details"].(map[string]any); ok {
		if name, ok := details["sessionName"].(string); ok {
			sender = &name
		}
	}
	return InboxNotice{Class: class, Sender: sender, Text: text, Meta: row["details"]}, true
}

func HeartbeatNoticeFields(jobID string, row CustomMessage) (InboxNotice, bool) {
	if len(row.Content.Blocks) != 0 {
		return InboxNotice{}, false
	}
	var meta any
	if len(row.Details) != 0 {
		decoder := json.NewDecoder(bytes.NewReader(row.Details))
		decoder.UseNumber()
		_ = decoder.Decode(&meta)
	}
	var raw json.RawMessage
	if len(row.Details) != 0 && json.Valid(row.Details) {
		raw, _ = types.NormalizeSerdeJSONValue(bytes.TrimSpace(row.Details))
	}
	snapshot, _ := json.Marshal(meta)
	return InboxNotice{Class: InboxClassHeartbeat, Sender: &jobID, Text: row.Content.Text, Meta: meta, metaRaw: raw, metaSnapshot: snapshot}, true
}
func ParseInboxPriority(s string) (InboxPriority, bool) {
	switch s {
	case "low":
		return InboxPriorityLow, true
	case "default":
		return InboxPriorityDefault, true
	case "medium":
		return InboxPriorityMedium, true
	case "high":
		return InboxPriorityHigh, true
	}
	return 0, false
}
func inboxPriority(class string, meta any) InboxPriority {
	if class != InboxClassAgentMessage {
		return InboxPriorityDefault
	}
	m, _ := meta.(map[string]any)
	if s, ok := m["priority"].(string); ok {
		if p, ok := ParseInboxPriority(s); ok {
			return p
		}
	}
	return InboxPriorityDefault
}
func (m InboxMessage) Priority() InboxPriority { return inboxPriority(m.Class, m.Meta) }
func (n InboxNotice) Priority() InboxPriority  { return inboxPriority(n.Class, n.Meta) }

type InboxReadFilter struct {
	Sender   *string `json:"sender,omitempty"`
	Class    *string `json:"class,omitempty"`
	SinceMS  *uint64 `json:"sinceMs,omitempty"`
	BeforeMS *uint64 `json:"beforeMs,omitempty"`
}

func (f *InboxReadFilter) UnmarshalJSON(data []byte) error {
	type wire InboxReadFilter
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var decoded wire
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	*f = InboxReadFilter(decoded)
	return nil
}

func (f InboxReadFilter) IsEmpty() bool {
	return f.Sender == nil && f.Class == nil && f.SinceMS == nil && f.BeforeMS == nil
}
func (f InboxReadFilter) matches(m InboxMessage) bool {
	return (f.Sender == nil || (m.Sender != nil && *f.Sender == *m.Sender)) && (f.Class == nil || m.Class == *f.Class) && (f.SinceMS == nil || m.ArrivedAtMS >= *f.SinceMS) && (f.BeforeMS == nil || m.ArrivedAtMS < *f.BeforeMS)
}

type inboxState struct {
	Messages []InboxMessage
	NextID   uint64
}
type SessionInbox struct {
	journal  string
	mu       sync.Mutex
	state    inboxState
	readHook func(*SessionInbox, string, []InboxMessage)
}

func OpenSessionInbox(dir string) *SessionInbox {
	x := &SessionInbox{}
	if dir != "" {
		x.journal = filepath.Join(dir, InboxJournalFile)
	}
	return x
}

func NewMemorySessionInbox() *SessionInbox  { return &SessionInbox{} }
func (s *SessionInbox) JournalPath() string { return s.journal }
func (s *SessionInbox) SetReadHook(hook func(*SessionInbox, string, []InboxMessage)) {
	s.mu.Lock()
	s.readHook = hook
	s.mu.Unlock()
}
func (s *SessionInbox) ReadHook() func(*SessionInbox, string, []InboxMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readHook
}
func (s *SessionInbox) Push(n InboxNotice, at uint64) InboxMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.NextID++
	m := InboxMessage{MailboxID: n.MailboxID, ID: fmt.Sprintf("inbox-%d", s.state.NextID), Class: n.Class, ArrivedAtMS: at, Sender: n.Sender, Text: n.Text, Meta: n.Meta, metaRaw: n.metaRaw, metaSnapshot: n.metaSnapshot}
	s.state.Messages = append(s.state.Messages, m)
	return m
}

// WithdrawBashCompletion removes a matching notice only after beforeRemove succeeds.
func (s *SessionInbox) WithdrawBashCompletion(pid uint32, command string, beforeRemove func(InboxMessage) error) (*InboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, m := range s.state.Messages {
		meta, _ := m.Meta.(map[string]any)
		var metaPID uint64
		switch value := meta["pid"].(type) {
		case float64:
			if value >= 0 && value <= math.MaxUint32 && math.Trunc(value) == value {
				metaPID = uint64(value)
			}
		case json.Number:
			metaPID, _ = strconv.ParseUint(string(value), 10, 32)
		case uint32:
			metaPID = uint64(value)
		case uint64:
			metaPID = value
		}
		c, _ := meta["command"].(string)
		if m.Class == InboxClassBashDone && metaPID == uint64(pid) && c == command {
			if beforeRemove != nil {
				if err := beforeRemove(m); err != nil {
					return nil, err
				}
			}
			s.state.Messages = append(s.state.Messages[:i], s.state.Messages[i+1:]...)
			return &m, nil
		}
	}
	return nil, nil
}
func (s *SessionInbox) Drain() []InboxMessage {
	s.mu.Lock()
	out := s.state.Messages
	s.state.Messages = nil
	s.mu.Unlock()
	return out
}
func (s *SessionInbox) DrainMatching(f InboxReadFilter) []InboxMessage {
	if f.IsEmpty() {
		return s.Drain()
	}
	s.mu.Lock()
	var out, keep []InboxMessage
	for _, m := range s.state.Messages {
		if f.matches(m) {
			out = append(out, m)
		} else {
			keep = append(keep, m)
		}
	}

	s.state.Messages = keep
	s.mu.Unlock()
	return out
}

// WithdrawMailboxIDs removes only the unread bodies for the specified durable inputs.
func (s *SessionInbox) WithdrawMailboxIDs(ids map[string]bool) {
	s.withdraw(func(m InboxMessage) bool { return ids[m.MailboxID] })
}

func (s *SessionInbox) WithdrawClass(class string) []InboxMessage {
	return s.withdraw(func(m InboxMessage) bool { return m.Class == class })
}
func (s *SessionInbox) WithdrawHeartbeat(job string) []InboxMessage {
	return s.withdraw(func(m InboxMessage) bool {
		return m.Class == InboxClassHeartbeat && m.Sender != nil && *m.Sender == job
	})
}
func (s *SessionInbox) withdraw(pred func(InboxMessage) bool) []InboxMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out, keep []InboxMessage
	for _, m := range s.state.Messages {
		if pred(m) {
			out = append(out, m)
		} else {
			keep = append(keep, m)
		}
	}
	s.state.Messages = keep
	return out
}
func (s *SessionInbox) WaitingMessages() []InboxMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]InboxMessage(nil), s.state.Messages...)
}
func (s *SessionInbox) WaitingIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := []string{}
	for _, m := range s.state.Messages {
		r = append(r, m.ID)
	}
	sort.Strings(r)
	return r
}
func (s *SessionInbox) Count() (int, *uint64, map[string]uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	classes := map[string]uint64{}
	for _, m := range s.state.Messages {
		classes[m.Class]++
	}
	var oldest *uint64
	if len(s.state.Messages) > 0 {
		x := s.state.Messages[0].ArrivedAtMS
		oldest = &x
	}
	return len(s.state.Messages), oldest, classes
}

func (m InboxMessage) serializedMeta() any {
	if m.metaRaw != nil {
		current, err := json.Marshal(m.Meta)
		if err == nil && bytes.Equal(current, m.metaSnapshot) {
			return m.metaRaw
		}
	}
	return m.Meta
}

func (m InboxMessage) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		ID          string  `json:"id"`
		Class       string  `json:"class"`
		ArrivedAtMS uint64  `json:"arrivedAtMs"`
		Sender      *string `json:"sender,omitempty"`
		Text        string  `json:"text"`
		Meta        any     `json:"meta"`
	}{m.ID, m.Class, m.ArrivedAtMS, m.Sender, m.Text, m.serializedMeta()})
}

func UtcHHMM(ms uint64) string {
	seconds := (ms / 1000) % 86400
	return fmt.Sprintf("%02d:%02d", seconds/3600, (seconds%3600)/60)
}
func ReminderNotice(count int) string {
	noun := "messages"
	if count == 1 {
		noun = "message"
	}
	return fmt.Sprintf("[inbox reminder] %d %s still waiting — rlm.inbox.read()", count, noun)
}
func ArrivalNotice(batch []InboxMessage, total int) (string, string) {
	if len(batch) == 0 {
		return "", ""
	}
	last := batch[len(batch)-1]
	classes := []string{}
	counts := map[string]int{}
	for _, m := range batch {
		if counts[m.Class] == 0 {
			classes = append(classes, m.Class)
		}
		counts[m.Class]++
	}
	var summary string
	if len(batch) == 1 {
		summary = fmt.Sprintf("1 new message (%s)", last.Class)
	} else if len(classes) == 1 {
		summary = fmt.Sprintf("%d new %s messages", len(batch), classes[0])
	} else {
		parts := []string{}
		for _, c := range classes {
			parts = append(parts, fmt.Sprintf("%d %s", counts[c], c))
		}
		summary = fmt.Sprintf("%d new messages (%s)", len(batch), strings.Join(parts, ", "))
	}
	window := UtcHHMM(last.ArrivedAtMS)
	if len(batch) > 1 {
		window = UtcHHMM(batch[0].ArrivedAtMS) + "-" + window
	}
	text := fmt.Sprintf("[inbox %s UTC] %s; %d unread. rlm.inbox.read()", window, summary, total)
	for _, message := range batch {
		switch message.Class {
		case InboxClassAgentMessage, InboxClassChildExited, InboxClassChildFailed:
			text += "\n" + message.Text
		}
	}
	return "Inbox: " + summary, text
}

// CreateInboxNoticeRow builds the custom row delivered for an inbox notice.
func CreateInboxNoticeRow(text, class string, timestamp uint64) map[string]any {
	return map[string]any{
		"role":       "custom",
		"customType": types.InboxNoticeCustomType,
		"content":    text,
		"display":    true,
		"details":    map[string]any{"sender": types.InboxNoticeSender, "class": class},
		"timestamp":  timestamp,
	}
}

func RegisterInboxHostHandlers(inbox *SessionInbox, handlers *HostRequestHandlers) {
	if inbox == nil || handlers == nil {
		return
	}
	handlers.Register(InboxReadRequestType, func(payload HostRequestPayload) (json.RawMessage, error) {
		filter, err := inboxReadFilterFromPayload(payload.Data)
		if err != nil {
			return nil, err
		}
		messages := inbox.DrainMatching(filter)
		if messages == nil {
			messages = []InboxMessage{}
		}
		if hook := inbox.ReadHook(); hook != nil {
			hook(inbox, payload.ToolCallID, messages)
		}
		result := map[string]any{"messages": messages, "drainedCount": len(messages)}
		return json.Marshal(result)
	})
	handlers.Register(InboxCountRequestType, func(HostRequestPayload) (json.RawMessage, error) {
		count, oldest, classes := inbox.Count()
		result := map[string]any{"count": count, "oldestArrivedAtMs": oldest, "classes": classes}
		return json.Marshal(result)
	})
}

func inboxReadFilterFromPayload(data json.RawMessage) (InboxReadFilter, error) {
	if len(data) == 0 || string(data) == "null" {
		return InboxReadFilter{}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return InboxReadFilter{}, err
	}
	delete(fields, "type")
	for name := range fields {
		switch name {
		case "sender", "class", "sinceMs", "beforeMs":
		default:
			return InboxReadFilter{}, fmt.Errorf("unknown field %q", name)
		}
	}
	cleaned, err := json.Marshal(fields)
	if err != nil {
		return InboxReadFilter{}, err
	}
	var filter InboxReadFilter
	if err := json.Unmarshal(cleaned, &filter); err != nil {
		return InboxReadFilter{}, err
	}
	return filter, nil
}
