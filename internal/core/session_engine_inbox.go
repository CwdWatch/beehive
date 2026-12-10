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
	"unicode/utf8"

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
	journal    string
	mu         sync.Mutex
	state      inboxState
	persistErr string
	readable   bool
	readHook   func(*SessionInbox, string, []InboxMessage)
}

// ReadLegacySessionInbox reads the last unread messages without modifying the legacy journal.
func ReadLegacySessionInbox(dir string) ([]InboxMessage, error) {
	inbox := &SessionInbox{journal: filepath.Join(dir, InboxJournalFile), readable: true}
	inbox.replay()
	if !inbox.readable {
		return nil, fmt.Errorf("legacy inbox journal %s is unreadable", inbox.journal)
	}
	return inbox.WaitingMessages(), nil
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
	m, _ := s.push(n, at, false)
	return m
}

// PushDurable rejects a notice if its configured journal cannot record it.
func (s *SessionInbox) PushDurable(n InboxNotice, at uint64) (InboxMessage, error) {
	return s.push(n, at, true)
}

func (s *SessionInbox) push(n InboxNotice, at uint64, durable bool) (InboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if durable && s.journal == "" && s.persistErr != "" {
		return InboxMessage{}, fmt.Errorf("%s", s.persistErr)
	}
	s.state.NextID++
	m := InboxMessage{MailboxID: n.MailboxID, ID: fmt.Sprintf("inbox-%d", s.state.NextID), Class: n.Class, ArrivedAtMS: at, Sender: n.Sender, Text: n.Text, Meta: n.Meta, metaRaw: n.metaRaw, metaSnapshot: n.metaSnapshot}
	if err := s.append(inboxMessageRecord(m)); err != nil && durable {
		s.state.NextID--
		return InboxMessage{}, err
	}
	s.state.Messages = append(s.state.Messages, m)
	return m, nil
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
			if err := s.append(inboxWithdrawnRecord{Kind: "withdrawn", ID: m.ID}); err != nil {
				return nil, err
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
		s.append(inboxReadRecord{Kind: "read", IDs: ids})
	}
	s.state.Messages = keep
	s.mu.Unlock()
	return out
}

// DiscardMailboxInputIDs removes legacy inbox copies of already-read or withdrawn mailbox inputs.
func (s *SessionInbox) DiscardMailboxInputIDs(ids map[string]bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed []string
	keep := make([]InboxMessage, 0, len(s.state.Messages))
	for _, message := range s.state.Messages {
		meta, _ := message.Meta.(map[string]any)
		id, _ := meta["id"].(string)
		if message.Class == InboxClassHeartbeat {
			id, _ = meta["mailboxInputId"].(string)
		}
		if (message.Class == InboxClassAgentMessage || message.Class == InboxClassHeartbeat) && ids[id] {
			removed = append(removed, message.ID)
		} else {
			keep = append(keep, message)
		}
	}
	if len(removed) == 0 {
		return nil
	}
	if err := s.append(inboxReadRecord{Kind: "read", IDs: removed}); err != nil {
		return err
	}
	s.state.Messages = keep
	return nil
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
		s.append(inboxWithdrawnRecord{Kind: "withdrawn", ID: m.ID})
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

type inboxWithdrawnRecord struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type inboxReadRecord struct {
	Kind string   `json:"kind"`
	IDs  []string `json:"ids"`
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

func inboxMessageRecord(m InboxMessage) any {
	return struct {
		Kind        string  `json:"kind"`
		ID          string  `json:"id"`
		Class       string  `json:"class"`
		ArrivedAtMS uint64  `json:"arrivedAtMs"`
		Sender      *string `json:"sender,omitempty"`
		Text        string  `json:"text"`
		Meta        any     `json:"meta"`
	}{"message", m.ID, m.Class, m.ArrivedAtMS, m.Sender, m.Text, m.serializedMeta()}
}

func (s *SessionInbox) append(v any) error {
	if s.journal == "" {
		return nil
	}
	if !s.readable {
		return fmt.Errorf("%s", s.persistErr)
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	e := encoder.Encode(v)
	b := bytes.TrimSuffix(types.LiteralSerdeJSONEscapes(encoded.Bytes()), []byte{'\n'})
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
		return fmt.Errorf("%s", s.persistErr)
	}
	return nil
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
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if !utf8.Valid(line) {
			s.readable = false
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(line, &fields) != nil {
			s.readable = false
			continue
		}
		var kind string
		if json.Unmarshal(fields["kind"], &kind) != nil {
			s.readable = false
			continue
		}
		required := []string{}
		switch kind {
		case "message":
			required = []string{"id", "class", "arrivedAtMs", "text"}
		case "withdrawn":
			required = []string{"id"}
		case "read":
			required = []string{"ids"}
		case "counter":
			required = []string{"nextId"}
		case "drained":
		default:
			s.readable = false
			continue
		}
		valid := true
		for _, field := range required {
			if len(fields[field]) == 0 || string(fields[field]) == "null" {
				valid = false
			}
		}
		if !valid {
			s.readable = false
			continue
		}
		if kind == "read" {
			var ids []json.RawMessage
			if json.Unmarshal(fields["ids"], &ids) != nil {
				s.readable = false
				continue
			}
			for _, id := range ids {
				if string(id) == "null" {
					valid = false
				}
			}
			if !valid {
				s.readable = false
				continue
			}
		}
		switch kind {
		case "message":
			messageFields := map[string]json.RawMessage{}
			for _, key := range []string{"id", "class", "arrivedAtMs", "sender", "text", "meta"} {
				if value, ok := fields[key]; ok {
					messageFields[key] = value
				}
			}
			cleaned, err := json.Marshal(messageFields)
			if err != nil {
				s.readable = false
				continue
			}
			var message InboxMessage
			decoder := json.NewDecoder(bytes.NewReader(cleaned))
			decoder.UseNumber()
			if decoder.Decode(&message) != nil {
				s.readable = false
				continue
			}
			if raw, ok := fields["meta"]; ok {
				message.metaRaw = raw
				message.metaSnapshot, _ = json.Marshal(message.Meta)
			}
			s.state.Messages = append(s.state.Messages, message)
			id := message.ID
			if index := strings.LastIndexByte(id, '-'); index >= 0 {
				id = id[index+1:]
			}
			if n, err := strconv.ParseUint(id, 10, 64); err == nil && n > s.state.NextID {
				s.state.NextID = n
			}
		case "drained":
			s.state.Messages = nil
		case "withdrawn":
			var id string
			if json.Unmarshal(fields["id"], &id) == nil {
				s.removeIDs(map[string]bool{id: true})
			} else {
				s.readable = false
			}
		case "read":
			var values []string
			if json.Unmarshal(fields["ids"], &values) != nil {
				s.readable = false
				continue
			}
			ids := make(map[string]bool, len(values))
			for _, id := range values {
				ids[id] = true
			}
			s.removeIDs(ids)
		case "counter":
			var nextID uint64
			if json.Unmarshal(fields["nextId"], &nextID) != nil {
				s.readable = false
			} else if nextID > s.state.NextID {
				s.state.NextID = nextID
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
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	writeRecord := func(record any) error {
		encoded.Reset()
		if err := encoder.Encode(record); err != nil {
			return err
		}
		_, err := tmp.Write(types.LiteralSerdeJSONEscapes(encoded.Bytes()))
		return err
	}
	err = writeRecord(map[string]any{"kind": "counter", "nextId": s.state.NextID})
	for _, message := range s.state.Messages {
		if err != nil {
			break
		}
		err = writeRecord(inboxMessageRecord(message))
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
		if err := inbox.PersistenceError(); err != nil {
			result["persistenceError"] = *err
		}
		return json.Marshal(result)
	})
	handlers.Register(InboxCountRequestType, func(HostRequestPayload) (json.RawMessage, error) {
		count, oldest, classes := inbox.Count()
		result := map[string]any{"count": count, "oldestArrivedAtMs": oldest, "classes": classes}
		if err := inbox.PersistenceError(); err != nil {
			result["persistenceError"] = *err
		}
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
