package daemon

import (
	"context"

	"encoding/json"
	"errors"
	"fmt"
	"github.com/csmoke66/beehive/internal/core"
	"sort"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

// MarshalJSON preserves the flattened session-entry envelope and field order.
func (e SessionStoreEntry) MarshalJSON() ([]byte, error) {
	out := types.NewOrderedObject()
	put := func(key string, value any) error {
		b, err := json.Marshal(value)
		if err == nil {
			out.Set(key, b)
		}
		return err
	}
	if err := put("type", e.Type); err != nil {
		return nil, err
	}
	if err := put("id", e.ID); err != nil {
		return nil, err
	}
	if err := put("parentId", e.ParentID); err != nil {
		return nil, err
	}
	if err := put("timestamp", e.Timestamp); err != nil {
		return nil, err
	}
	added := make(map[string]bool, len(e.Fields))
	for _, key := range e.fieldOrder {
		if raw, ok := e.Fields[key]; ok {
			out.Set(key, raw)
			added[key] = true
		}
	}
	keys := make([]string, 0, len(e.Fields))
	for key := range e.Fields {
		if !added[key] {
			switch key {
			case "type", "id", "parentId", "timestamp":
				continue
			}
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		out.Set(key, e.Fields[key])
	}
	return json.Marshal(out)
}

// marshalSessionLine uses Rust's literal encoding for HTML characters and Unicode
// separators, including in nested RawMessages already escaped by encoding/json.
func marshalSessionLine(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return types.LiteralSerdeJSONEscapes(data), nil
}

// SessionHeaderLine encodes a session header with its discriminating type tag.
func SessionHeaderLine(h SessionHeader) ([]byte, error) {
	raw, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	var header types.OrderedObject
	if err = json.Unmarshal(raw, &header); err != nil {
		return nil, err
	}
	out := types.NewOrderedObject()
	tag, _ := json.Marshal("session")
	out.Set("type", tag)
	for _, key := range header.Keys {
		out.Set(key, header.Values[key])
	}
	return marshalSessionLine(out)
}

const sessionWorkClockEntryType = "session_work_clock"
const anthropicWarningShownCustomType = "anthropic_subscription_warning_shown"

func sessionEntryFields(value any) map[string]json.RawMessage {
	encoded, _ := json.Marshal(value)
	fields := make(map[string]json.RawMessage)
	_ = json.Unmarshal(encoded, &fields)
	return fields
}

func (s *SessionFile) AppendSessionState(status string) string {
	return s.AppendEntry("session_state", sessionEntryFields(map[string]any{"state": map[string]string{"status": status}}), NowISO())
}

func (s *SessionFile) AppendSessionInfo(name string) string {
	return s.AppendEntry("session_info", sessionEntryFields(map[string]string{"name": strings.TrimSpace(name)}), NowISO())
}

func (s *SessionFile) AppendModelChange(provider, modelID string) string {
	return s.AppendEntry("model_change", sessionEntryFields(map[string]string{"provider": provider, "modelId": modelID}), NowISO())
}

func (s *SessionFile) AppendThinkingLevelChange(level string) string {
	return s.AppendEntry("thinking_level_change", sessionEntryFields(map[string]string{"thinkingLevel": level}), NowISO())
}

func (s *SessionFile) PersistCompactionClock(activeMS uint64, compactionEpoch *string) (string, error) {
	return s.PersistEntry(sessionWorkClockEntryType, sessionEntryFields(map[string]any{"activeMsSinceCompaction": activeMS, "compactionEpoch": compactionEpoch}), NowISO())
}

func (s *SessionFile) MarkAnthropicWarningShown() error {
	_, err := s.PersistEntry("custom", sessionEntryFields(map[string]any{"customType": anthropicWarningShownCustomType, "data": map[string]bool{"shown": true}}), NowISO())
	return err
}

// PersistEntry appends and syncs one new row before linking it into the store.
func (s *SessionFile) PersistEntry(kind string, fields map[string]json.RawMessage, timestamp string) (string, error) {
	return s.persistEntryOrdered(kind, fields, nil, timestamp)
}

func (s *SessionFile) persistEntryOrdered(kind string, fields map[string]json.RawMessage, order []string, timestamp string) (string, error) {
	if s.pendingRewrite {
		return "", fmt.Errorf("session branch replacement requires rewrite")
	}
	if err := s.confirmChildUsageWrite(); err != nil {
		return "", err
	}
	id := s.nextEntryID()
	parent := s.ActiveLeafID()
	e := SessionStoreEntry{Type: kind, ID: id, ParentID: parent, Timestamp: timestamp, Fields: fields, fieldOrder: order}
	if s.Path == "" {
		s.appendIndexedEntry(e)
		s.LeafID = id
		s.publishStoreAppend(e)
		return id, nil
	}
	store, err := core.DefaultTranscripts()
	if err != nil {
		return "", err
	}
	if _, err := store.Header(context.Background(), core.SessionIDFromRef(s.Path)); err != nil {
		if !errors.Is(err, core.ErrNoTranscript) {
			return "", err
		}
		if _, windowed := s.windowView(); windowed {
			return "", fmt.Errorf("window-backed session is missing")
		}
		if err := s.Rewrite(); err != nil {
			return "", err
		}
	}
	line, err := marshalSessionLine(e)
	if err != nil {
		return "", err
	}
	if err := store.Append(context.Background(), core.SessionIDFromRef(s.Path), string(line)); err != nil {
		return "", err
	}
	s.appendIndexedEntry(e)
	s.LeafID = id
	s.publishStoreAppend(e)
	return id, nil
}

// Rewrite atomically writes a complete session. A window omits older rows.
func (s *SessionFile) Rewrite() error {
	if err := s.rewriteWithEntry(nil); err != nil {
		return err
	}
	s.hasPending, s.pendingRewrite = false, false
	s.publishStoreState()
	return nil
}

func (s *SessionFile) rewriteWithEntry(extra *SessionStoreEntry) error {
	if err := s.confirmChildUsageWrite(); err != nil {
		return err
	}
	if _, windowed := s.windowView(); windowed {
		return fmt.Errorf("full history required before rewriting session")
	}
	if s.Path == "" {
		return nil
	}
	store, err := core.DefaultTranscripts()
	if err != nil {
		return err
	}
	header, err := SessionHeaderLine(s.Header)
	if err != nil {
		return err
	}
	lines := make([]string, 0, len(s.Entries)+1)
	for _, entry := range s.Entries {
		line, err := marshalSessionLine(entry)
		if err != nil {
			return err
		}
		lines = append(lines, string(line))
	}
	if extra != nil {
		line, err := marshalSessionLine(*extra)
		if err != nil {
			return err
		}
		lines = append(lines, string(line))
	}
	return store.Replace(context.Background(), core.SessionIDFromRef(s.Path), string(header), lines)
}

// PersistAppended durably writes entries added since start. The store must have
// been created or loaded from the same path before this call.
func (s *SessionFile) PersistAppended(start int) error {
	if s.pendingRewrite {
		return fmt.Errorf("session branch replacement requires rewrite")
	}
	if err := s.confirmChildUsageWrite(); err != nil {
		return err
	}
	if start < 0 || start > len(s.Entries) {
		return fmt.Errorf("invalid session append start %d for %d entries", start, len(s.Entries))
	}
	if s.Path == "" {
		return fmt.Errorf("session path is empty")
	}
	store, err := core.DefaultTranscripts()
	if err != nil {
		return err
	}
	lines := make([]string, 0, len(s.Entries)-start)
	for _, entry := range s.Entries[start:] {
		line, err := marshalSessionLine(entry)
		if err != nil {
			return err
		}
		lines = append(lines, string(line))
	}
	if err := store.Append(context.Background(), core.SessionIDFromRef(s.Path), lines...); err != nil {
		return err
	}
	if s.hasPending && start <= s.pendingStart {
		s.hasPending = false
	}
	s.publishStoreAppends(s.Entries[start:])
	return nil
}
