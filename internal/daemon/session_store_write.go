package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	first := bytes.IndexByte(data, '\\')
	if first == -1 {
		return data, nil
	}
	out := data[:first]
	for i := first; i < len(data); {
		if data[i] != '\\' {
			out = append(out, data[i])
			i++
			continue
		}
		if i+6 <= len(data) {
			var literal string
			switch string(data[i : i+6]) {
			case `\u003c`, `\u003C`:
				literal = "<"
			case `\u003e`, `\u003E`:
				literal = ">"
			case `\u0026`:
				literal = "&"
			case `\u2028`:
				literal = "\u2028"
			case `\u2029`:
				literal = "\u2029"
			}
			if literal != "" {
				out = append(out, literal...)
				i += 6
				continue
			}
		}
		// Copy the complete escape so a literal backslash never starts a match.
		out = append(out, data[i:i+2]...)
		i += 2
	}
	return out, nil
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
	if err := s.confirmChildUsageWrite(); err != nil {
		return "", err
	}
	id := s.nextEntryID()
	var parent *string
	if s.LeafID != "" {
		p := s.LeafID
		parent = &p
	}
	e := SessionStoreEntry{Type: kind, ID: id, ParentID: parent, Timestamp: timestamp, Fields: fields, fieldOrder: order}
	if s.Path == "" {
		s.appendIndexedEntry(e)
		s.LeafID = id
		return id, nil
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0700); err != nil {
		return "", fmt.Errorf("create session directory: %w", err)
	}
	f, err := os.OpenFile(s.Path, os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("append session: %w", err)
		}
		if _, windowed := s.windowView(); windowed {
			return "", fmt.Errorf("window-backed session file is missing")
		}
		if err = s.Rewrite(); err != nil {
			return "", err
		}
		f, err = os.OpenFile(s.Path, os.O_RDWR|os.O_APPEND, 0600)
		if err != nil {
			return "", err
		}
	}
	if info, statErr := f.Stat(); statErr != nil {
		err = statErr
	} else if info.Size() > 0 {
		var last [1]byte
		if _, err = f.ReadAt(last[:], info.Size()-1); err == nil && last[0] != '\n' {
			_, err = f.Write([]byte{'\n'})
		}
	}
	b, marshalErr := marshalSessionLine(e)
	if err == nil {
		err = marshalErr
	}
	if err == nil {
		b = append(b, '\n')
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return "", fmt.Errorf("persist session entry: %w", err)
	}
	if closeErr != nil {
		return "", closeErr
	}
	s.appendIndexedEntry(e)
	s.LeafID = id
	return id, nil
}

// Rewrite atomically writes a complete session. A window omits older rows.
func (s *SessionFile) Rewrite() error {
	return s.rewriteWithEntry(nil)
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
	if err := os.MkdirAll(filepath.Dir(s.Path), 0700); err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h, err := SessionHeaderLine(s.Header)
	if err == nil {
		_, err = f.Write(append(h, '\n'))
	}
	for _, e := range s.Entries {
		if err != nil {
			break
		}
		var b []byte
		b, err = marshalSessionLine(e)
		if err == nil {
			_, err = f.Write(append(b, '\n'))
		}
	}
	if err == nil && extra != nil {
		var b []byte
		b, err = marshalSessionLine(*extra)
		if err == nil {
			_, err = f.Write(append(b, '\n'))
		}
	}
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write session: %w", err)
	}
	if err = os.Rename(tmp, s.Path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace session: %w", err)
	}
	return nil
}

// PersistAppended durably writes entries added since start. The store must have
// been created or loaded from the same path before this call.
func (s *SessionFile) PersistAppended(start int) error {
	if err := s.confirmChildUsageWrite(); err != nil {
		return err
	}
	if start < 0 || start > len(s.Entries) {
		return fmt.Errorf("invalid session append start %d for %d entries", start, len(s.Entries))
	}
	if s.Path == "" {
		return fmt.Errorf("session path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0700); err != nil {
		return fmt.Errorf("create session directory: %w", err)
	}
	file, err := os.OpenFile(s.Path, os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return fmt.Errorf("append session: %w", err)
	}
	if info, statErr := file.Stat(); statErr != nil {
		err = statErr
	} else if info.Size() > 0 {
		var last [1]byte
		if _, err = file.ReadAt(last[:], info.Size()-1); err == nil && last[0] != '\n' {
			_, err = file.Write([]byte{'\n'})
		}
	}
	for _, entry := range s.Entries[start:] {
		if err != nil {
			break
		}
		line, marshalErr := marshalSessionLine(entry)
		if marshalErr != nil {
			err = marshalErr
			break
		}
		line = append(line, '\n')
		if _, err = file.Write(line); err != nil {
			break
		}
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return fmt.Errorf("persist appended session entries: %w", err)
	}
	if closeErr != nil {
		return fmt.Errorf("close session file: %w", closeErr)
	}
	return nil
}
