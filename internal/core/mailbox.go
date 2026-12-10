package core

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/csmoke66/beehive/internal/db"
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

// Mailbox is a durable single-owner input queue. It is not goroutine-safe.
type Mailbox struct {
	db        *db.DB
	sessionID string
	order     []string
	pending   map[string]Input
	seen      map[string]string
	imports   map[string]bool
	notified  map[string]bool
	closed    bool
}

// OpenMailboxDB opens a mailbox and recovers its pending inputs from the database.
func OpenMailboxDB(d *db.DB, sessionID string) (*Mailbox, error) {
	if d == nil || sessionID == "" {
		return nil, errors.New("mailbox requires database and session ID")
	}
	m := &Mailbox{db: d, sessionID: sessionID, pending: map[string]Input{}, seen: map[string]string{}, imports: map[string]bool{}, notified: map[string]bool{}}
	rows, err := d.Query(`SELECT payload FROM mailbox_events WHERE session_id = ? ORDER BY seq`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var record mailboxRecord
		if err := json.Unmarshal([]byte(payload), &record); err != nil {
			return nil, err
		}
		if err := m.apply(record); err != nil {
			return nil, err
		}
	}
	return m, rows.Err()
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

func (m *Mailbox) append(r mailboxRecord) error {
	if m.closed {
		return errors.New("mailbox is closed")
	}
	if err := appendMailboxRecord(m.db, m.sessionID, r); err != nil {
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

// RestoreLegacyUnreadMany restores unread inputs and records their import marker atomically.
func (m *Mailbox) RestoreLegacyUnreadMany(inputs []Input, marker string) error {
	if m.closed {
		return errors.New("mailbox is closed")
	}
	if marker == "" {
		return errors.New("empty legacy source")
	}
	if m.imports[marker] {
		return nil
	}
	staged := *m
	staged.order = slices.Clone(m.order)
	staged.pending = maps.Clone(m.pending)
	staged.seen = maps.Clone(m.seen)
	staged.imports = maps.Clone(m.imports)
	staged.notified = maps.Clone(m.notified)
	var records []mailboxRecord
	for _, input := range inputs {
		if input.ID == "" || input.Kind != "inbox" {
			return errors.New("invalid legacy inbox input")
		}
		var r mailboxRecord
		switch staged.seen[input.ID] {
		case "":
			r = mailboxRecord{Action: "accepted", Input: &input}
		case "delivered":
			r = mailboxRecord{Action: "restored_unread", Input: &input}
		default:
			continue
		}
		input.Message = append(json.RawMessage(nil), input.Message...)
		input.Images = append(json.RawMessage(nil), input.Images...)
		r.Input = &input
		if err := staged.apply(r); err != nil {
			return err
		}
		records = append(records, r)
	}
	records = append(records, mailboxRecord{Action: "imported", ID: marker})
	if err := staged.apply(records[len(records)-1]); err != nil {
		return err
	}
	if err := m.db.Tx(context.Background(), func(tx *sql.Tx) error {
		for _, r := range records {
			if err := insertMailboxRecord(tx, m.sessionID, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	*m = staged
	return nil
}

// AcceptReplacing admits an input and withdraws the given pending IDs in one durable record.
func (m *Mailbox) AcceptReplacing(item *Input, ids []string) error {
	if len(ids) == 0 {
		return m.Accept(item)
	}
	if item == nil || item.ID == "" {
		return errors.New("replacement input requires an id")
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

// Compact is unnecessary because SQLite owns storage compaction.
func (m *Mailbox) Compact() error { return nil }

// Close releases the mailbox. The database handle is shared by the process.
func (m *Mailbox) Close() error { m.closed = true; return nil }
