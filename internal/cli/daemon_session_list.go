package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type SessionSummary struct {
	ID                            string `json:"id"`
	SessionID                     string `json:"sessionId"`
	SessionName                   string `json:"sessionName,omitempty"`
	Lifecycle, Activity           string
	Modified                      string `json:"modified,omitempty"`
	Model                         string
	MessageCount, AttachedClients uint64
	ActiveSessionID               string `json:"activeSessionId,omitempty"`
}

func mapAt(v any, path string) (any, bool) {
	cur := v
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[part]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}
func stringAt(v any, k string) string { x, _ := mapAt(v, k); s, _ := x.(string); return s }
func numberAt(v any, k string) (uint64, bool) {
	x, ok := mapAt(v, k)
	if !ok {
		return 0, false
	}
	n, ok := x.(float64)
	return uint64(n), ok && n >= 0
}
func ValidatedSessionValues(data any) ([]json.RawMessage, bool) {
	m, ok := data.(map[string]any)
	if !ok {
		return nil, false
	}
	ss, ok := m["sessions"].([]any)
	if !ok {
		return nil, false
	}
	raw := make([]json.RawMessage, 0, len(ss))
	for _, v := range ss {
		if !IsSessionSummary(v) {
			return nil, false
		}
		b, _ := json.Marshal(v)
		raw = append(raw, b)
	}
	return raw, true
}
func IsSessionSummary(v any) bool {
	for _, k := range []string{"id", "sessionId", "cwd", "lifecycle", "activity"} {
		if stringAt(v, k) == "" {
			return false
		}
	}
	for _, k := range []string{"isSessionActive", "isStreaming", "isCompacting"} {
		x, _ := mapAt(v, k)
		if _, ok := x.(bool); !ok {
			return false
		}
	}
	if _, ok := numberAt(v, "attachedClients"); !ok {
		return false
	}
	if _, ok := numberAt(v, "messageCount"); !ok {
		return false
	}
	a, ok := mapAt(v, "sessionActions")
	if !ok {
		return false
	}
	if _, ok := numberAt(v, "sessionActions.queuedCount"); !ok {
		return false
	}
	m, ok := a.(map[string]any)
	if !ok {
		return false
	}
	_, s := m["steering"].([]any)
	_, f := m["followUps"].([]any)
	return s && f
}
func LiveSessionSummary(v any) bool {
	return IsSessionSummary(v) && stringAt(v, "activeSessionId") != ""
}
func FormatSessionDisplayID(id string) string {
	r := []rune(id)
	if len(r) > 12 {
		return string(r[:12])
	}
	return id
}
func MatchesSessionIDSuffix(candidate, suffix string) bool {
	return suffix != "" && strings.HasSuffix(candidate, suffix)
}
func FormatSessionAge(modified *string, nowMS uint64) string {
	if modified == nil {
		return ""
	}
	t, e := time.Parse(time.RFC3339Nano, *modified)
	if e != nil {
		return ""
	}
	d := time.Duration(int64(nowMS)-t.UnixMilli()) * time.Millisecond
	if d < 0 {
		return "now"
	}
	if d < time.Minute {
		return "now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}
func ParseISOMs(text string) (int64, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999Z07:00", "2006-01-02"} {
		if t, e := time.Parse(layout, text); e == nil {
			return t.UnixMilli(), true
		}
	}
	return 0, false
}
func FormatSessionsTable(sessions []map[string]any) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-12s  %-12s  %-10s  %-5s  %s\n", "ID", "STATUS", "MODEL", "MSGS", "NAME")
	for _, s := range sessions {
		fmt.Fprintf(&b, "%-12s  %-12s  %-10s  %-5v  %s\n", FormatSessionDisplayID(stringAt(s, "sessionId")), stringAt(s, "activity"), stringAt(s, "model.id"), s["messageCount"], stringAt(s, "sessionName"))
	}
	return strings.TrimRight(b.String(), "\n")
}

var _ = utf8.RuneCountInString
