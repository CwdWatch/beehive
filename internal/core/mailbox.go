package core

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Input is one durable input to a session. Message contains custom message JSON.
type Input struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	Lane      string          `json:"lane,omitempty"`
	Priority  string          `json:"priority,omitempty"`
	Text      string          `json:"text,omitempty"`
	Message   json.RawMessage `json:"message,omitempty"`
	Images    json.RawMessage `json:"images,omitempty"`
	Sender    string          `json:"sender,omitempty"`
	CreatedAt time.Time       `json:"created_at,omitempty"`
}

type mailboxRecord struct {
	Action string   `json:"action"`
	Input  *Input   `json:"input,omitempty"`
	Inputs []Input  `json:"inputs,omitempty"`
	ID     string   `json:"id,omitempty"`
	State  string   `json:"state,omitempty"`
	IDs    []string `json:"ids,omitempty"`
}
type mailboxLine struct {
	Record   json.RawMessage `json:"record"`
	Checksum string          `json:"checksum"`
}

// Mailbox is a durable single-writer input log. It is not goroutine-safe.
type Mailbox struct {
	path     string
	file     *os.File
	order    []string
	pending  map[string]Input
	seen     map[string]string
	imports  map[string]bool
	notified map[string]bool
	failed   error
	write    func(*os.File, []byte) (int, error)
	syncFile func(*os.File) error
	rename   func(string, string) error
	syncDir  func(string) error
}

func syncMailboxDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// OpenMailbox opens or creates a mailbox, recovering its pending inputs.
func OpenMailbox(path string) (*Mailbox, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		f, err = os.OpenFile(path, os.O_RDWR, 0600)
	}
	if err != nil {
		return nil, err
	}
	m := &Mailbox{path: path, file: f, pending: map[string]Input{}, seen: map[string]string{}, imports: map[string]bool{}, notified: map[string]bool{}, write: (*os.File).Write, syncFile: (*os.File).Sync, rename: os.Rename, syncDir: syncMailboxDir}
	// Sync even for an existing file: a previous create may have failed its directory sync.
	if err = m.syncDir(filepath.Dir(path)); err != nil {
		f.Close()
		return nil, err
	}
	if err = m.load(); err != nil {
		f.Close()
		return nil, err
	}
	return m, nil
}

func (m *Mailbox) load() error {
	r := bufio.NewReader(m.file)
	var offset int64
	for {
		line, err := r.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return err
		}
		if err == io.EOF {
			if len(line) > 0 {
				if e := m.file.Truncate(offset); e != nil {
					return e
				}
				if e := m.file.Sync(); e != nil {
					return e
				}
			}
			break
		}
		var envelope mailboxLine
		if e := json.Unmarshal(line, &envelope); e != nil {
			return fmt.Errorf("mailbox at %d: %w", offset, e)
		}
		sum := sha256.Sum256(envelope.Record)
		if hex.EncodeToString(sum[:]) != envelope.Checksum {
			return fmt.Errorf("mailbox at %d: checksum mismatch", offset)
		}
		var record mailboxRecord
		if e := json.Unmarshal(envelope.Record, &record); e != nil {
			return fmt.Errorf("mailbox at %d: %w", offset, e)
		}
		if e := m.apply(record); e != nil {
			return fmt.Errorf("mailbox at %d: %w", offset, e)
		}
		offset += int64(len(line))
	}
	_, err := m.file.Seek(0, io.SeekEnd)
	return err
}

func (m *Mailbox) apply(r mailboxRecord) error {
	switch r.Action {
	case "accepted":
		if r.Input == nil || r.Input.ID == "" || m.seen[r.Input.ID] != "" {
			return errors.New("invalid or duplicate accepted id")
		}
		m.seen[r.Input.ID] = "accepted"
		m.pending[r.Input.ID] = *r.Input
		m.order = append(m.order, r.Input.ID)
	case "accepted_batch":
		if len(r.Inputs) == 0 {
			return errors.New("empty accepted batch")
		}
		ids := make(map[string]bool, len(r.Inputs))
		for _, input := range r.Inputs {
			if input.ID == "" || m.seen[input.ID] != "" || ids[input.ID] {
				return errors.New("invalid or duplicate batch id")
			}
			ids[input.ID] = true
		}
		for _, input := range r.Inputs {
			m.seen[input.ID] = "accepted"
			m.pending[input.ID] = input
			m.order = append(m.order, input.ID)
		}
	case "replaced":
		if r.Input == nil || r.Input.ID == "" || m.seen[r.Input.ID] != "" {
			return errors.New("invalid replacement id")
		}
		for _, id := range r.IDs {
			if _, ok := m.pending[id]; !ok {
				return errors.New("invalid replaced id")
			}
		}
		for _, id := range r.IDs {
			m.seen[id] = "withdrawn"
			delete(m.pending, id)
		}
		m.seen[r.Input.ID] = "accepted"
		m.pending[r.Input.ID] = *r.Input
		m.order = append(m.order, r.Input.ID)
	case "discarded":
		if _, ok := m.pending[r.ID]; !ok {
			return errors.New("invalid discarded id")
		}
		delete(m.pending, r.ID)
		delete(m.seen, r.ID)
		delete(m.notified, r.ID)
		for i, id := range m.order {
			if id == r.ID {
				m.order = append(m.order[:i], m.order[i+1:]...)
				break
			}
		}
	case "reordered":
		if len(r.IDs) != len(m.pending) {
			return errors.New("invalid mailbox order")
		}
		ids := make(map[string]bool, len(r.IDs))
		for _, id := range r.IDs {
			if _, ok := m.pending[id]; !ok || ids[id] {
				return errors.New("invalid mailbox order")
			}
			ids[id] = true
		}
		m.order = append([]string(nil), r.IDs...)
	case "updated":
		if r.Input == nil || m.seen[r.Input.ID] != "accepted" {
			return errors.New("invalid updated id")
		}
		m.pending[r.Input.ID] = *r.Input
	case "restored_unread":
		if r.Input == nil || r.Input.ID == "" || m.seen[r.Input.ID] != "delivered" || r.Input.Kind != "inbox" {
			return errors.New("invalid restored unread input")
		}
		m.seen[r.Input.ID] = "accepted"
		m.pending[r.Input.ID] = *r.Input
		m.notified[r.Input.ID] = true
		found := false
		for _, id := range m.order {
			if id == r.Input.ID {
				found = true
				break
			}
		}
		if !found {
			m.order = append(m.order, r.Input.ID)
		}
	case "consumed":
		for _, id := range r.IDs {
			if m.seen[id] == "" {
				return errors.New("unknown consumed id")
			}
		}
		for _, id := range r.IDs {
			if input, ok := m.pending[id]; ok {
				if input.Kind == "inbox" {
					m.notified[id] = true
				} else {
					m.seen[id] = "delivered"
					delete(m.pending, id)
				}
			}
		}
	case "withdrawn", "delivered":
		if m.seen[r.ID] == "" {
			return errors.New("unknown settled id")
		}
		m.seen[r.ID] = r.Action
		delete(m.pending, r.ID)
		delete(m.notified, r.ID)
	case "withdrawn_many", "delivered_many":
		for _, id := range r.IDs {
			if m.seen[id] == "" {
				return errors.New("unknown settled id")
			}
		}
		state := "withdrawn"
		if r.Action == "delivered_many" {
			state = "delivered"
		}
		for _, id := range r.IDs {
			m.seen[id] = state
			delete(m.pending, id)
			delete(m.notified, id)
		}
	case "imported":
		if r.ID == "" || m.imports[r.ID] {
			return errors.New("invalid import marker")
		}
		m.imports[r.ID] = true
	case "settled":
		if r.ID == "" || m.seen[r.ID] != "" || (r.State != "delivered" && r.State != "withdrawn") {
			return errors.New("invalid settled id")
		}
		m.seen[r.ID] = r.State
	default:
		return errors.New("invalid mailbox action")
	}
	return nil
}

func encodeMailboxRecord(r mailboxRecord) ([]byte, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	line, err := json.Marshal(mailboxLine{Record: b, Checksum: hex.EncodeToString(sum[:])})
	if err != nil {
		return nil, err
	}
	return append(line, '\n'), nil
}
func (m *Mailbox) append(r mailboxRecord) error {
	if m.failed != nil {
		return fmt.Errorf("mailbox requires reopening: %w", m.failed)
	}
	b, err := encodeMailboxRecord(r)
	if err != nil {
		return err
	}
	n, err := m.write(m.file, b)
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = m.syncFile(m.file)
	}
	if err != nil {
		m.failed = err
		return err
	}
	return m.apply(r)
}

// Accept assigns an ID when absent and durably accepts an input. Retrying a known ID is a no-op.
func (m *Mailbox) Accept(item *Input) error {
	if item == nil {
		return errors.New("nil input")
	}
	if item.ID == "" {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		item.ID = hex.EncodeToString(b[:])
	}
	if m.failed != nil {
		return fmt.Errorf("mailbox requires reopening: %w", m.failed)
	}
	if m.seen[item.ID] != "" {
		return nil
	}
	// Copy variable-length JSON so callers cannot mutate the mailbox state.
	copyItem := *item
	copyItem.Message = append(json.RawMessage(nil), item.Message...)
	copyItem.Images = append(json.RawMessage(nil), item.Images...)
	return m.append(mailboxRecord{Action: "accepted", Input: &copyItem})
}

// AcceptBatch assigns missing IDs and durably accepts all new inputs in one record.
// Retrying previously accepted IDs is a no-op.
func (m *Mailbox) AcceptBatch(items []*Input) error {
	if m.failed != nil {
		return fmt.Errorf("mailbox requires reopening: %w", m.failed)
	}
	inputs := make([]Input, 0, len(items))
	ids := make(map[string]bool, len(items))
	for _, item := range items {
		if item == nil {
			return errors.New("nil input")
		}
		if item.ID == "" {
			var b [16]byte
			if _, err := rand.Read(b[:]); err != nil {
				return err
			}
			item.ID = hex.EncodeToString(b[:])
		}
		if m.seen[item.ID] != "" || ids[item.ID] {
			continue
		}
		ids[item.ID] = true
		copyItem := *item
		copyItem.Message = append(json.RawMessage(nil), item.Message...)
		copyItem.Images = append(json.RawMessage(nil), item.Images...)
		inputs = append(inputs, copyItem)
	}
	if len(inputs) == 0 {
		return nil
	}
	return m.append(mailboxRecord{Action: "accepted_batch", Inputs: inputs})
}

// RestoreLegacyUnread recovers a legacy unread inbox body after its old wake was delivered.
func (m *Mailbox) RestoreLegacyUnread(input Input) error {
	if input.ID == "" || input.Kind != "inbox" {
		return errors.New("invalid legacy inbox input")
	}
	if m.seen[input.ID] == "" {
		return m.Accept(&input)
	}
	if m.seen[input.ID] != "delivered" {
		return nil
	}
	input.Message = append(json.RawMessage(nil), input.Message...)
	return m.append(mailboxRecord{Action: "restored_unread", Input: &input})
}

// AcceptReplacing admits an input and withdraws the given pending IDs in one durable record.
func (m *Mailbox) AcceptReplacing(item *Input, ids []string) error {
	if len(ids) == 0 {
		return m.Accept(item)
	}
	if item == nil || item.ID == "" {
		return errors.New("replacement input requires an id")
	}
	if m.failed != nil {
		return fmt.Errorf("mailbox requires reopening: %w", m.failed)
	}
	if m.seen[item.ID] != "" {
		return nil
	}
	for _, id := range ids {
		if _, ok := m.pending[id]; !ok {
			return fmt.Errorf("input %q is not pending", id)
		}
	}
	copyItem := *item
	copyItem.Message = append(json.RawMessage(nil), item.Message...)
	copyItem.Images = append(json.RawMessage(nil), item.Images...)
	return m.append(mailboxRecord{Action: "replaced", Input: &copyItem, IDs: append([]string(nil), ids...)})
}

// Discard rolls back a pending admission that failed before acknowledgement.
func (m *Mailbox) Discard(id string) error {
	if _, ok := m.pending[id]; !ok {
		return fmt.Errorf("input %q is not pending", id)
	}
	return m.append(mailboxRecord{Action: "discarded", ID: id})
}

// Reorder durably records the order of all pending input IDs.
func (m *Mailbox) Reorder(ids []string) error {
	if len(ids) != len(m.pending) {
		return errors.New("invalid mailbox order")
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if _, ok := m.pending[id]; !ok || seen[id] {
			return errors.New("invalid mailbox order")
		}
		seen[id] = true
	}
	return m.append(mailboxRecord{Action: "reordered", IDs: ids})
}

// Update durably replaces the payload of an accepted, pending input.
func (m *Mailbox) Update(item Input) error {
	if _, ok := m.pending[item.ID]; !ok {
		return fmt.Errorf("input %q is not pending", item.ID)
	}
	item.Message = append(json.RawMessage(nil), item.Message...)
	item.Images = append(json.RawMessage(nil), item.Images...)
	return m.append(mailboxRecord{Action: "updated", Input: &item})
}

// Withdraw durably removes a pending input. Settling an already settled ID is idempotent.
func (m *Mailbox) Withdraw(id string) error { return m.settle(id, "withdrawn") }

// WithdrawMany durably removes a group of pending inputs in one record.
func (m *Mailbox) WithdrawMany(ids []string) error {
	pending := make([]string, 0, len(ids))
	for _, id := range ids {
		if m.seen[id] == "" {
			return fmt.Errorf("unknown input id %q", id)
		}
		if _, ok := m.pending[id]; ok {
			pending = append(pending, id)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	return m.append(mailboxRecord{Action: "withdrawn_many", IDs: pending})
}

// ConsumeMany marks queue inputs delivered and inbox arrivals notified while retaining unread bodies.
func (m *Mailbox) ConsumeMany(ids []string) error {
	var changed []string
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if m.seen[id] == "" {
			return fmt.Errorf("unknown input id %q", id)
		}
		if input, ok := m.pending[id]; ok && !seen[id] && (input.Kind != "inbox" || !m.notified[id]) {
			changed = append(changed, id)
			seen[id] = true
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return m.append(mailboxRecord{Action: "consumed", IDs: changed})
}

// Notified reports that an unread inbox input has already reached the transcript.
func (m *Mailbox) Notified(id string) bool { return m.notified[id] }

// DeliverMany durably marks a group of pending inputs as delivered.
func (m *Mailbox) DeliverMany(ids []string) error {
	pending := make([]string, 0, len(ids))
	for _, id := range ids {
		if m.seen[id] == "" {
			return fmt.Errorf("unknown input id %q", id)
		}
		if _, ok := m.pending[id]; ok {
			pending = append(pending, id)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	return m.append(mailboxRecord{Action: "delivered_many", IDs: pending})
}

// Delivered durably marks a pending input as delivered.
func (m *Mailbox) Delivered(id string) error { return m.settle(id, "delivered") }
func (m *Mailbox) settle(id, action string) error {
	if m.seen[id] == "" {
		return fmt.Errorf("unknown input id %q", id)
	}
	if _, ok := m.pending[id]; !ok {
		return nil
	}
	return m.append(mailboxRecord{Action: action, ID: id})
}

// LegacyImported reports whether a legacy source has been completely imported.
func (m *Mailbox) LegacyImported(source string) bool { return m.imports[source] }

// MarkLegacyImported durably completes an idempotent legacy source import.
func (m *Mailbox) MarkLegacyImported(source string) error {
	if source == "" {
		return errors.New("empty legacy source")
	}
	if m.imports[source] {
		return nil
	}
	return m.append(mailboxRecord{Action: "imported", ID: source})
}

// Has reports whether an input ID has been accepted, including settled IDs.
func (m *Mailbox) Has(id string) bool { return m.seen[id] != "" }

// Withdrawn reports whether an input was withdrawn.
func (m *Mailbox) Withdrawn(id string) bool { return m.seen[id] == "withdrawn" }

// Pending returns inputs in admission order.
func (m *Mailbox) Pending() []Input {
	out := make([]Input, 0, len(m.pending))
	for _, id := range m.order {
		if item, ok := m.pending[id]; ok {
			item.Message = append(json.RawMessage(nil), item.Message...)
			item.Images = append(json.RawMessage(nil), item.Images...)
			out = append(out, item)
		}
	}
	return out
}

// Recover settles inputs already recorded in the transcript.
func (m *Mailbox) Recover(transcriptHasID func(string) bool) error {
	for _, item := range m.Pending() {
		if transcriptHasID(item.ID) {
			if err := m.Delivered(item.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// Compact atomically replaces the log with pending inputs and settled ID markers.
func (m *Mailbox) Compact() error {
	if m.failed != nil {
		return fmt.Errorf("mailbox requires reopening: %w", m.failed)
	}
	dir := filepath.Dir(m.path)
	f, err := os.CreateTemp(dir, ".mailbox-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	for _, item := range m.Pending() {
		b, e := encodeMailboxRecord(mailboxRecord{Action: "accepted", Input: &item})
		if e != nil {
			f.Close()
			return e
		}
		n, e := m.write(f, b)
		if e == nil && n != len(b) {
			e = io.ErrShortWrite
		}
		if e != nil {
			f.Close()
			return e
		}
	}
	if len(m.notified) > 0 {
		ids := make([]string, 0, len(m.notified))
		for id := range m.notified {
			ids = append(ids, id)
		}
		b, e := encodeMailboxRecord(mailboxRecord{Action: "consumed", IDs: ids})
		if e != nil {
			f.Close()
			return e
		}
		n, e := m.write(f, b)
		if e == nil && n != len(b) {
			e = io.ErrShortWrite
		}
		if e != nil {
			f.Close()
			return e
		}
	}
	for source := range m.imports {
		b, e := encodeMailboxRecord(mailboxRecord{Action: "imported", ID: source})
		if e != nil {
			f.Close()
			return e
		}
		n, e := m.write(f, b)
		if e == nil && n != len(b) {
			e = io.ErrShortWrite
		}
		if e != nil {
			f.Close()
			return e
		}
	}
	for id, state := range m.seen {
		if state == "accepted" {
			continue
		}
		b, e := encodeMailboxRecord(mailboxRecord{Action: "settled", ID: id, State: state})
		if e != nil {
			f.Close()
			return e
		}
		n, e := m.write(f, b)
		if e == nil && n != len(b) {
			e = io.ErrShortWrite
		}
		if e != nil {
			f.Close()
			return e
		}
	}
	if err = m.syncFile(f); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = m.rename(name, m.path); err != nil {
		return err
	}
	// After rename any failure requires reopening, never append to the old inode.
	m.failed = errors.New("compaction interrupted after rename")
	if err = m.syncDir(dir); err != nil {
		return err
	}
	newFile, err := os.OpenFile(m.path, os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	if err = m.file.Close(); err != nil {
		newFile.Close()
		return err
	}
	m.file = newFile
	m.failed = nil
	return nil
}

// Close closes the mailbox file.
func (m *Mailbox) Close() error { return m.file.Close() }
