package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"os"
	"path/filepath"
	"time"
)

type contextJSONField struct {
	key   string
	value json.RawMessage
}

func orderedObject(raw json.RawMessage) ([]contextJSONField, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, false
	}
	fields := make([]contextJSONField, 0)
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return nil, false
		}
		key, ok := token.(string)
		if !ok {
			return nil, false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, false
		}
		found := false
		for i := range fields {
			if fields[i].key == key {
				fields[i].value = value
				found = true
				break
			}
		}
		if !found {
			fields = append(fields, contextJSONField{key, value})
		}
	}
	if _, err = decoder.Token(); err != nil {
		return nil, false
	}
	if decoder.Decode(new(any)) == nil {
		return nil, false
	}
	return fields, true
}
func contextField(fields []contextJSONField, key string) (json.RawMessage, bool) {
	for _, f := range fields {
		if f.key == key {
			return f.value, true
		}
	}
	return nil, false
}
func putContextField(fields *[]contextJSONField, key string, value any) {
	if _, ok := contextField(*fields, key); ok {
		return
	}
	encoded, err := json.Marshal(value)
	if err == nil {
		*fields = append(*fields, contextJSONField{key, encoded})
	}
}
func writeContextObject(fields []contextJSONField) json.RawMessage {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			out.WriteByte(',')
		}
		key, _ := json.Marshal(f.key)
		out.Write(key)
		out.WriteByte(':')
		out.Write(f.value)
	}
	out.WriteByte('}')
	return out.Bytes()
}

// ContextMessageDefaults applies the same defaults as the daemon's set_session_context path.
func ContextMessageDefaults(raw json.RawMessage, model map[string]any, now uint64) json.RawMessage {
	fields, ok := orderedObject(raw)
	if !ok {
		return raw
	}
	putContextField(&fields, "timestamp", now)
	var role string
	if v, ok := contextField(fields, "role"); ok {
		_ = json.Unmarshal(v, &role)
	}
	if role == "system" {
		for i := range fields {
			if fields[i].key == "role" {
				fields[i].value = json.RawMessage(`"custom"`)
			}
		}
		putContextField(&fields, "customType", "system")
		putContextField(&fields, "display", true)
		role = "custom"
	}
	if role == "assistant" {
		if content, ok := contextField(fields, "content"); ok {
			var text string
			if json.Unmarshal(content, &text) == nil {
				value, _ := json.Marshal([]map[string]any{{"type": "text", "text": text}})
				for i := range fields {
					if fields[i].key == "content" {
						fields[i].value = value
					}
				}
			}
		}
		for _, name := range []string{"api", "provider", "model"} {
			src := name
			if name == "model" {
				src = "id"
			}
			value := any("")
			if model != nil && model[src] != nil {
				value = model[src]
			}
			putContextField(&fields, name, value)
		}
		putContextField(&fields, "usage", map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 0, "cost": map[string]int{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "total": 0}})
		var blocks []struct {
			Type string `json:"type"`
		}
		content, _ := contextField(fields, "content")
		_ = json.Unmarshal(content, &blocks)
		reason := "stop"
		for _, b := range blocks {
			if b.Type == "toolCall" {
				reason = "toolUse"
				break
			}
		}
		putContextField(&fields, "stopReason", reason)
	} else if role == "toolResult" {
		putContextField(&fields, "isError", false)
	}
	return writeContextObject(fields)
}

// ContextEditUnavailableError is the stable state error for edits during a turn or compaction.
func ContextEditUnavailableError(busy, compacting bool) error {
	if busy || compacting {
		return fmt.Errorf("Cannot edit the context while a turn or compaction is running")
	}
	return nil
}

// ApplyEditedContext validates, appends a compaction cut and edited messages, then rebuilds the live context.
func ApplyEditedContext(store *SessionFile, messages []json.RawMessage, current []json.RawMessage, now time.Time, rebuild func([]SessionStoreEntry) error) (bool, error) {
	if len(messages) == len(current) {
		same := true
		for i := range messages {
			if !jsonEquivalent(messages[i], current[i]) {
				same = false
				break
			}
		}
		if same {
			return false, nil
		}
	}
	parsed := make([]types.AgentMessage, len(messages))
	for i, raw := range messages {
		if err := json.Unmarshal(raw, &parsed[i]); err != nil {
			return false, fmt.Errorf("Invalid message %d: %w", i+1, err)
		}
	}
	summary := ""
	tokensBefore := uint64(0)
	var customInstructions, harnessDigest, harnessFingerprint *string
	stamp := now.UTC().Format("2006-01-02T15:04:05.000Z")
	rest := messages
	if len(parsed) > 0 && parsed[0].Role == "compactionSummary" {
		var v struct {
			Summary                 string  `json:"summary"`
			TokensBefore            uint64  `json:"tokensBefore"`
			Timestamp               uint64  `json:"timestamp"`
			CustomInstructions      *string `json:"customInstructions"`
			HarnessDigest           *string `json:"harnessDigest"`
			HarnessStateFingerprint *string `json:"harnessStateFingerprint"`
		}
		if err := json.Unmarshal(messages[0], &v); err != nil {
			return false, fmt.Errorf("Invalid message 1: %w", err)
		}
		summary, tokensBefore = v.Summary, v.TokensBefore
		customInstructions, harnessDigest, harnessFingerprint = v.CustomInstructions, v.HarnessDigest, v.HarnessStateFingerprint
		if v.Timestamp > 0 {
			stamp = time.UnixMilli(int64(v.Timestamp)).UTC().Format("2006-01-02T15:04:05.000Z")
		}
		rest = messages[1:]
	}
	details, _ := json.Marshal(struct {
		ReadFiles     []string `json:"readFiles"`
		ModifiedFiles []string `json:"modifiedFiles"`
	}{[]string{}, []string{}})
	fields := map[string]json.RawMessage{}
	putRaw := func(k string, v any) {
		b, err := json.Marshal(v)
		if err == nil {
			fields[k] = b
		}
	}
	putRaw("summary", summary)
	putRaw("firstKeptEntryId", "")
	putRaw("tokensBefore", tokensBefore)
	fields["details"] = details
	putRaw("fromHook", false)
	if customInstructions != nil {
		putRaw("customInstructions", customInstructions)
	}
	if harnessDigest != nil {
		putRaw("harnessDigest", harnessDigest)
	}
	if harnessFingerprint != nil {
		putRaw("harnessStateFingerprint", harnessFingerprint)
	}
	if _, err := persistContextEntryOrdered(store, "compaction", fields, []string{"summary", "firstKeptEntryId", "tokensBefore", "details", "fromHook", "customInstructions", "harnessDigest", "harnessStateFingerprint"}, stamp); err != nil {
		return false, err
	}
	for _, message := range rest {
		v, _ := json.Marshal(message)
		entry := map[string]json.RawMessage{"message": v}
		if _, err := persistContextEntryOrdered(store, "message", entry, []string{"message"}, now.UTC().Format("2006-01-02T15:04:05.000Z")); err != nil {
			return false, err
		}
	}
	branch := store.Branch()
	if rebuild != nil {
		if err := rebuild(branch); err != nil {
			return true, fmt.Errorf("Context saved, but the live session could not rebuild it: %w", err)
		}
	}
	return true, nil
}
func jsonEquivalent(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	left, _ := json.Marshal(x)
	right, _ := json.Marshal(y)
	return bytes.Equal(left, right)
}

func persistContextEntryOrdered(store *SessionFile, kind string, fields map[string]json.RawMessage, order []string, timestamp string) (string, error) {
	if err := store.confirmChildUsageWrite(); err != nil {
		return "", err
	}
	id := newSessionStoreEntryID(store.byID)
	var parent *string
	if store.LeafID != "" {
		p := store.LeafID
		parent = &p
	}
	entry := SessionStoreEntry{Type: kind, ID: id, ParentID: parent, Timestamp: timestamp, Fields: fields, fieldOrder: order}
	if err := os.MkdirAll(filepath.Dir(store.Path), 0700); err != nil {
		return "", fmt.Errorf("create session directory: %w", err)
	}
	file, err := os.OpenFile(store.Path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return "", fmt.Errorf("append session: %w", err)
	}
	raw, err := json.Marshal(entry)
	if err == nil {
		raw = append(raw, '\n')
		_, err = file.Write(raw)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return "", fmt.Errorf("persist session entry: %w", err)
	}
	if closeErr != nil {
		return "", closeErr
	}
	store.byID[id] = len(store.Entries)
	store.Entries = append(store.Entries, entry)
	store.LeafID = id
	return id, nil
}
