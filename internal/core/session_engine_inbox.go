package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/types"
)

const (
	InboxReadRequestType        = "rlm.inbox.read"
	InboxCountRequestType       = "rlm.inbox.count"
	InboxJournalFile            = "inbox.jsonl"
	InboxPersistenceErrorClause = "(inbox persistence failed; messages are memory-only)"
	InboxClassBashDone          = "bash-done"
	InboxClassFactoryProgress   = "factory-progress"
	InboxClassAgentMessage      = "agent-message"
	InboxClassChildExited       = "child-exited"
	InboxClassChildFailed       = "child-failed"
	InboxClassHeartbeat         = "heartbeat"
)

type InboxMessage struct {
	ID          string  `json:"id"`
	Class       string  `json:"class"`
	ArrivedAtMS uint64  `json:"arrivedAtMs"`
	Sender      *string `json:"sender,omitempty"`
	Text        string  `json:"text"`
	Meta        any     `json:"meta"`
}
type InboxNotice struct {
	Class  string
	Sender *string
	Text   string
	Meta   any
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
	meta := map[string]any(nil)
	if len(notice.Row.Details) != 0 {
		_ = json.Unmarshal(notice.Row.Details, &meta)
	}
	if class == InboxClassBashDone && meta != nil {
		if code, ok := meta["exitCode"].(float64); ok && math.Trunc(code) == code {
			if code == 0 {
				meta["exitClass"] = "success"
			} else {
				meta["exitClass"] = "failure"
			}
		}
	}
	senderKey := "command"
	if class == InboxClassFactoryProgress {
		senderKey = "runId"
	}
	var sender *string
	if value, ok := meta[senderKey].(string); ok {
		sender = &value
	}
	return InboxNotice{Class: class, Sender: sender, Text: notice.Row.Content.Text, Meta: meta}, true
}

func ChildStatusNoticeFields(custom any) (InboxNotice, bool) {
	var row struct {
		CustomType string `json:"customType"`
		Content    any    `json:"content"`
		Details    any    `json:"details"`
	}
	encoded, err := json.Marshal(custom)
	if err != nil || json.Unmarshal(encoded, &row) != nil {
		return InboxNotice{}, false
	}
	class := ""
	switch row.CustomType {
	case RlmChildTerminalNoticeCustomType:
		class = InboxClassChildExited
	case RlmChildFailureCustomType:
		class = InboxClassChildFailed
	default:
		return InboxNotice{}, false
	}
	text, ok := row.Content.(string)
	if !ok {
		return InboxNotice{}, false
	}
	var sender *string
	if details, ok := row.Details.(map[string]any); ok {
		if name, ok := details["sessionName"].(string); ok {
			sender = &name
		}
	}
	return InboxNotice{Class: class, Sender: sender, Text: text, Meta: row.Details}, true
}

func HeartbeatNoticeFields(jobID string, row CustomMessage) (InboxNotice, bool) {
	if len(row.Content.Blocks) != 0 {
		return InboxNotice{}, false
	}
	var meta any
	if len(row.Details) != 0 {
		_ = json.Unmarshal(row.Details, &meta)
	}
	return InboxNotice{Class: InboxClassHeartbeat, Sender: &jobID, Text: row.Content.Text, Meta: meta}, true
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
	journal    string
	mu         sync.Mutex
	state      inboxState
	persistErr string
	readable   bool
	readHook   func(*SessionInbox)
}

func OpenSessionInbox(dir string) *SessionInbox {
	x := &SessionInbox{}
	if dir == "" {
		return x
	}
	_ = os.MkdirAll(dir, 0700)
	x.journal = filepath.Join(dir, InboxJournalFile)
	x.readable = true
	x.replay()
	if x.readable {
		x.compact()
	} else {
		x.journal = ""
		x.persistErr = filepath.Join(dir, InboxJournalFile) + ": unreadable"
	}
	return x
}

func OpenOrReuseSessionInbox(existing *SessionInbox, dir string) *SessionInbox {
	wanted := ""
	if dir != "" {
		wanted = filepath.Join(dir, InboxJournalFile)
	}
	if existing != nil && wanted != "" && existing.JournalPath() == wanted {
		return existing
	}
	return OpenSessionInbox(dir)
}

func NewMemorySessionInbox() *SessionInbox  { return &SessionInbox{} }
func (s *SessionInbox) JournalPath() string { return s.journal }
func (s *SessionInbox) SetReadHook(hook func(*SessionInbox)) {
	s.mu.Lock()
	s.readHook = hook
	s.mu.Unlock()
}
func (s *SessionInbox) ReadHook() func(*SessionInbox) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readHook
}
func (s *SessionInbox) PersistenceError() *string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.persistErr == "" {
		return nil
	}
	v := s.persistErr
	return &v
}
func (s *SessionInbox) WithPersistenceErrorClause(text string) string {
	if s.PersistenceError() != nil {
		return text + " " + InboxPersistenceErrorClause
	}
	return text
}
func (s *SessionInbox) Push(n InboxNotice, at uint64) InboxMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.NextID++
	m := InboxMessage{ID: fmt.Sprintf("inbox-%d", s.state.NextID), Class: n.Class, ArrivedAtMS: at, Sender: n.Sender, Text: n.Text, Meta: n.Meta}
	s.append(inboxMessageRecord(m))
	s.state.Messages = append(s.state.Messages, m)
	return m
}
func (s *SessionInbox) WithdrawBashCompletion(pid uint32, command string) *InboxMessage {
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
			s.append(map[string]any{"kind": "withdrawn", "id": m.ID})
			s.state.Messages = append(s.state.Messages[:i], s.state.Messages[i+1:]...)
			return &m
		}
	}
	return nil
}
func (s *SessionInbox) Drain() []InboxMessage {
	s.mu.Lock()
	out := s.state.Messages
	s.append(map[string]any{"kind": "drained"})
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
	if len(out) > 0 {
		ids := []string{}
		for _, m := range out {
			ids = append(ids, m.ID)
		}
		s.append(map[string]any{"kind": "read", "ids": ids})
	}
	s.state.Messages = keep
	s.mu.Unlock()
	return out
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
	for _, m := range out {
		s.append(map[string]any{"kind": "withdrawn", "id": m.ID})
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

type inboxMessageJournalRecord struct {
	Kind string `json:"kind"`
	InboxMessage
}

func inboxMessageRecord(m InboxMessage) inboxMessageJournalRecord {
	return inboxMessageJournalRecord{Kind: "message", InboxMessage: m}
}

func (s *SessionInbox) append(v any) {
	if s.journal == "" {
		return
	}
	b, e := json.Marshal(v)
	if e == nil {
		f, er := os.OpenFile(s.journal, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0600)
		if er == nil {
			start, _ := f.Seek(0, 2)
			if start > 0 {
				var last [1]byte
				if _, x := f.ReadAt(last[:], start-1); x == nil && last[0] != '\n' {
					_, er = f.Write([]byte{'\n'})
				}
			}
			if er == nil {
				line := append(b, '\n')
				_, er = f.Write(line)
			}
			if er != nil && start >= 0 {
				_ = f.Truncate(start)
			}
			closeErr := f.Close()
			if er == nil {
				er = closeErr
			}
		}
		e = er
	}
	if e != nil {
		s.persistErr = s.journal + ": " + e.Error()
	}
}
func (s *SessionInbox) replay() {
	b, err := os.ReadFile(s.journal)
	if err != nil {
		if !os.IsNotExist(err) {
			s.persistErr = s.journal + ": " + err.Error()
			s.readable = false
		}
		return
	}
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		var record struct {
			Kind   string   `json:"kind"`
			ID     string   `json:"id"`
			IDs    []string `json:"ids"`
			NextID uint64   `json:"nextId"`
		}
		if json.Unmarshal(line, &record) != nil {
			continue
		}
		switch record.Kind {
		case "message":
			var message InboxMessage
			if json.Unmarshal(line, &message) != nil {
				continue
			}
			s.state.Messages = append(s.state.Messages, message)
			if n, err := strconv.ParseUint(strings.TrimPrefix(message.ID, "inbox-"), 10, 64); err == nil && n > s.state.NextID {
				s.state.NextID = n
			}
		case "drained":
			s.state.Messages = nil
		case "withdrawn":
			s.removeIDs(map[string]bool{record.ID: true})
		case "read":
			ids := make(map[string]bool, len(record.IDs))
			for _, id := range record.IDs {
				ids[id] = true
			}
			s.removeIDs(ids)
		case "counter":
			if record.NextID > s.state.NextID {
				s.state.NextID = record.NextID
			}
		}
	}
}

func (s *SessionInbox) removeIDs(ids map[string]bool) {
	keep := s.state.Messages[:0]
	for _, m := range s.state.Messages {
		if !ids[m.ID] {
			keep = append(keep, m)
		}
	}
	s.state.Messages = keep
}
func (s *SessionInbox) compact() {
	if s.journal == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tmp, err := os.CreateTemp(filepath.Dir(s.journal), "inbox-*.tmp")
	if err != nil {
		s.persistErr = s.journal + ": " + err.Error()
		return
	}
	encoder := json.NewEncoder(tmp)
	err = encoder.Encode(map[string]any{"kind": "counter", "nextId": s.state.NextID})
	for _, message := range s.state.Messages {
		if err == nil {
			err = encoder.Encode(inboxMessageRecord(message))
		}
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.journal)
	}
	if err == nil {
		var dir *os.File
		dir, err = os.Open(filepath.Dir(s.journal))
		if err == nil {
			err = dir.Sync()
			if closeErr := dir.Close(); err == nil {
				err = closeErr
			}
		}
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		s.persistErr = s.journal + ": " + err.Error()
		return
	}
	s.persistErr = ""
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
	return "Inbox: " + summary, fmt.Sprintf("[inbox %s UTC] %s; %d unread. rlm.inbox.read()", window, summary, total)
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
		if hook := inbox.ReadHook(); hook != nil {
			hook(inbox)
		}
		return json.Marshal(map[string]any{"messages": messages, "drainedCount": len(messages)})
	})
	handlers.Register(InboxCountRequestType, func(HostRequestPayload) (json.RawMessage, error) {
		count, oldest, classes := inbox.Count()
		return json.Marshal(map[string]any{"count": count, "oldestArrivedAtMs": oldest, "classes": classes})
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
