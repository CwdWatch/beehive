package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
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

func InboxClassForCustomType(customType string) string {
	switch customType {
	case ASYNC_BASH_COMPLETION_CUSTOM_TYPE:
		return InboxClassBashDone
	case FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE:
		return InboxClassFactoryProgress
	}
	return ""
}
func InboxNoticeFields(customType, text string, details map[string]any) (InboxNotice, bool) {
	class := InboxClassForCustomType(customType)
	if class == "" {
		return InboxNotice{}, false
	}
	meta := map[string]any{}
	for k, v := range details {
		meta[k] = v
	}
	if class == InboxClassBashDone {
		if code, ok := meta["exitCode"].(float64); ok {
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
	if v, ok := meta[senderKey].(string); ok {
		sender = &v
	}
	return InboxNotice{Class: class, Sender: sender, Text: text, Meta: meta}, true
}
func ChildStatusNoticeFields(customType, text string, details map[string]any) (InboxNotice, bool) {
	class := ""
	switch customType {
	case "rlm_child_terminal_notice":
		class = InboxClassChildExited
	case "rlm_child_failure":
		class = InboxClassChildFailed
	default:
		return InboxNotice{}, false
	}
	var sender *string
	if v, ok := details["sessionName"].(string); ok {
		sender = &v
	}
	return InboxNotice{Class: class, Sender: sender, Text: text, Meta: details}, true
}
func HeartbeatNoticeFields(jobID, text string, details any) InboxNotice {
	return InboxNotice{Class: InboxClassHeartbeat, Sender: &jobID, Text: text, Meta: details}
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
	if dir != "" {
		_ = os.MkdirAll(dir, 0700)
		x.journal = filepath.Join(dir, InboxJournalFile)
		x.readable = true
		x.replay()
		if x.readable {
			x.compact()
		} else {
			x.journal = ""
		}
	}
	return x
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
		p, _ := meta["pid"].(float64)
		c, _ := meta["command"].(string)
		if m.Class == InboxClassBashDone && uint32(p) == pid && c == command {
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
	if hook := s.ReadHook(); hook != nil {
		hook(s)
	}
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
	if hook := s.ReadHook(); hook != nil {
		hook(s)
	}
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
func inboxMessageRecord(m InboxMessage) map[string]any {
	b, _ := json.Marshal(m)
	var fields map[string]any
	_ = json.Unmarshal(b, &fields)
	fields["kind"] = "message"
	return fields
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
		s.persistErr = e.Error()
	}
}
func (s *SessionInbox) replay() {
	b, e := os.ReadFile(s.journal)
	if e != nil {
		if !os.IsNotExist(e) {
			s.persistErr = e.Error()
			s.readable = false
		}
		return
	}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		var v struct {
			Kind string `json:"kind"`
			InboxMessage
			ID   string   `json:"id"`
			IDs  []string `json:"ids"`
			Next uint64   `json:"nextId"`
		}
		if json.Unmarshal(sc.Bytes(), &v) != nil {
			continue
		}
		switch v.Kind {
		case "message":
			s.state.Messages = append(s.state.Messages, v.InboxMessage)
			fmt.Sscanf(v.InboxMessage.ID, "inbox-%d", &s.state.NextID)
		case "drained":
			s.state.Messages = nil
		case "withdrawn":
			s.removeIDs(map[string]bool{v.ID: true})
		case "read":
			m := map[string]bool{}
			for _, id := range v.IDs {
				m[id] = true
			}
			s.removeIDs(m)
		case "counter":
			if v.Next > s.state.NextID {
				s.state.NextID = v.Next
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
	f, e := os.CreateTemp(filepath.Dir(s.journal), "inbox-*.tmp")
	if e != nil {
		s.persistErr = e.Error()
		return
	}
	enc := json.NewEncoder(f)
	_ = enc.Encode(map[string]any{"kind": "counter", "nextId": s.state.NextID})
	for _, m := range s.state.Messages {
		_ = enc.Encode(inboxMessageRecord(m))
	}
	e = f.Sync()
	f.Close()
	if e == nil {
		e = os.Rename(f.Name(), s.journal)
	} else {
		_ = os.Remove(f.Name())
	}
	if e != nil {
		s.persistErr = e.Error()
	} else {
		s.persistErr = ""
	}
}
func UtcHHMM(ms uint64) string { return time.UnixMilli(int64(ms)).UTC().Format("15:04") }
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
