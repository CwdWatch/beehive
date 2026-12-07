package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/csmoke66/beehive/internal/types"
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
	parsed, err := parseEditedContext(messages)
	if err != nil {
		return false, err
	}
	return applyEditedContext(store, messages, parsed, current, now, rebuild)
}

func parseEditedContext(messages []json.RawMessage) ([]types.AgentMessage, error) {
	parsed := make([]types.AgentMessage, len(messages))
	for i, raw := range messages {
		if err := json.Unmarshal(raw, &parsed[i]); err != nil {
			return nil, fmt.Errorf("Invalid message %d: %w", i+1, err)
		}
	}
	return parsed, nil
}

func applyEditedContext(store *SessionFile, messages []json.RawMessage, parsed []types.AgentMessage, current []json.RawMessage, now time.Time, rebuild func([]SessionStoreEntry) error) (bool, error) {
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
		stamp = time.UnixMilli(int64(v.Timestamp)).UTC().Format("2006-01-02T15:04:05.000Z")
		rest = messages[1:]
		parsed = parsed[1:]
	}
	rest = append([]json.RawMessage(nil), rest...)
	for i, message := range rest {
		if parsed[i].Role == "custom" {
			var object types.OrderedObject
			if err := json.Unmarshal(parsed[i].Raw, &object); err != nil {
				return false, err
			}
			var content types.UserContent
			if err := json.Unmarshal(object.Values["content"], &content); err != nil {
				return false, err
			}
			encodedContent, err := json.Marshal(content)
			if err != nil {
				return false, err
			}
			object.Set("content", encodedContent)
			ordered := types.NewOrderedObject()
			for _, key := range []string{"role", "customType", "content", "display", "details", "timestamp"} {
				if value, present := object.Values[key]; present && (key != "details" || string(value) != "null") {
					ordered.Set(key, value)
				}
			}
			for _, key := range object.Keys {
				switch key {
				case "role", "customType", "content", "display", "details", "timestamp":
				default:
					ordered.Set(key, object.Values[key])
				}
			}
			encoded, err := json.Marshal(ordered)
			if err != nil {
				return false, err
			}
			rest[i] = encoded
			continue
		}
		if parsed[i].Role == "branchSummary" {
			var summary types.BranchSummaryMessage
			if err := json.Unmarshal(message, &summary); err != nil {
				return false, fmt.Errorf("Invalid branchSummary message: %w", err)
			}
			encoded, err := json.Marshal(struct {
				Role string `json:"role"`
				types.BranchSummaryMessage
			}{Role: "branchSummary", BranchSummaryMessage: summary})
			if err != nil {
				return false, err
			}
			rest[i] = encoded
			continue
		}
		if parsed[i].Role != "assistant" && parsed[i].Role != "toolResult" {
			continue
		}
		var typed types.Message
		if err := json.Unmarshal(message, &typed); err != nil {
			return false, fmt.Errorf("Invalid %s message: %w", parsed[i].Role, err)
		}
		var object types.OrderedObject
		if err := json.Unmarshal(message, &object); err != nil {
			return false, err
		}
		// The flat codec treats type as a discriminator. Here it is an extra field.
		var extraFields *types.OrderedObject
		if typed.Assistant != nil {
			extraFields = &typed.Assistant.Rest
		} else {
			extraFields = &typed.ToolResult.Rest
		}
		if _, present := object.Values["type"]; present {
			extras := types.NewOrderedObject()
			for _, key := range object.Keys {
				if _, extra := extraFields.Values[key]; extra || key == "type" {
					extras.Set(key, object.Values[key])
				}
			}
			*extraFields = extras
		}
		if typed.Assistant != nil && typed.Assistant.StopReason == "tool_calls" {
			typed.Assistant.StopReason = types.StopReasonToolUse
		}
		encoded, err := json.Marshal(typed)
		if err != nil {
			return false, err
		}
		rest[i] = encoded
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
	if _, err := store.persistEntryOrdered("compaction", fields, []string{"summary", "firstKeptEntryId", "tokensBefore", "details", "fromHook", "customInstructions", "harnessDigest", "harnessStateFingerprint"}, stamp); err != nil {
		return false, err
	}
	for _, message := range rest {
		entry := map[string]json.RawMessage{"message": message}
		if _, err := store.PersistEntry("message", entry, now.UTC().Format("2006-01-02T15:04:05.000Z")); err != nil {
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
	decode := func(raw json.RawMessage, value *any) error {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		return decoder.Decode(value)
	}
	var x, y any
	if decode(a, &x) != nil || decode(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	for _, value := range []any{x, y} {
		message, ok := value.(map[string]any)
		if !ok {
			continue
		}
		switch message["role"] {
		case "branchSummary":
			for key := range message {
				switch key {
				case "role", "summary", "fromId", "timestamp":
				default:
					delete(message, key)
				}
			}
		case "custom":
			if message["details"] == nil {
				delete(message, "details")
			}
		case "bashExecution":
			if message["exitCode"] == nil {
				delete(message, "exitCode")
			}
		case "toolResult":
			if message["toolName"] == "" {
				delete(message, "toolName")
			}
			if message["details"] == nil {
				delete(message, "details")
			}
		case "assistant":
			if message["responseId"] == nil {
				delete(message, "responseId")
			}
			if message["stopReason"] == "tool_calls" {
				message["stopReason"] = string(types.StopReasonToolUse)
			}
		}
	}
	return reflect.DeepEqual(x, y)
}
