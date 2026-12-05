package cli

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

const displayIDLength = 12

var listStatusOrder = [...]string{"working", "idle", "archived"}

type SessionSummary struct {
	ID              string `json:"id"`
	SessionID       string `json:"sessionId"`
	SessionName     string `json:"sessionName,omitempty"`
	Lifecycle       string `json:"lifecycle"`
	Activity        string `json:"activity"`
	Modified        string `json:"modified,omitempty"`
	Model           string `json:"model,omitempty"`
	MessageCount    uint64 `json:"messageCount"`
	AttachedClients uint64 `json:"attachedClients"`
	ActiveSessionID string `json:"activeSessionId,omitempty"`
}

func (s SessionSummary) listStatus() string {
	if s.Lifecycle == "archived" {
		return "archived"
	}
	if s.Activity == "working" {
		return "working"
	}
	return "idle"
}
func (s SessionSummary) listStatusOrder() int {
	for i, status := range listStatusOrder {
		if status == s.listStatus() {
			return i
		}
	}
	return len(listStatusOrder)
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
func stringValue(v any, path string) (string, bool) {
	x, ok := mapAt(v, path)
	if !ok {
		return "", false
	}
	s, ok := x.(string)
	return s, ok
}
func stringAt(v any, path string) string { s, _ := stringValue(v, path); return s }
func boolValue(v any, path string) (bool, bool) {
	x, ok := mapAt(v, path)
	if !ok {
		return false, false
	}
	value, ok := x.(bool)
	return value, ok
}
func numberAt(v any, path string) (uint64, bool) {
	x, ok := mapAt(v, path)
	if !ok {
		return 0, false
	}
	var n float64
	switch value := x.(type) {
	case float64:
		n = value
	case float32:
		n = float64(value)
	case int:
		n = float64(value)
	case int8:
		n = float64(value)
	case int16:
		n = float64(value)
	case int32:
		n = float64(value)
	case int64:
		n = float64(value)
	case uint:
		n = float64(value)
	case uint8:
		n = float64(value)
	case uint16:
		n = float64(value)
	case uint32:
		n = float64(value)
	case uint64:
		n = float64(value)
	case json.Number:
		parsed, e := value.Float64()
		if e != nil {
			return 0, false
		}
		n = parsed
	default:
		return 0, false
	}
	if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n >= math.Exp2(64) {
		return 0, false
	}
	return uint64(n), true
}
func IsSessionSummary(v any) bool {
	for _, key := range []string{"id", "sessionId", "cwd", "lifecycle", "activity"} {
		if _, ok := stringValue(v, key); !ok {
			return false
		}
	}
	for _, key := range []string{"isSessionActive", "isStreaming", "isCompacting"} {
		if _, ok := boolValue(v, key); !ok {
			return false
		}
	}
	if _, ok := numberAt(v, "attachedClients"); !ok {
		return false
	}
	if _, ok := numberAt(v, "messageCount"); !ok {
		return false
	}
	if _, present := mapAt(v, "unfinishedActionCount"); present {
		if _, ok := numberAt(v, "unfinishedActionCount"); !ok {
			return false
		}
	}
	actions, ok := mapAt(v, "sessionActions")
	if !ok {
		return false
	}
	if _, ok := numberAt(v, "sessionActions.queuedCount"); !ok {
		return false
	}
	m, ok := actions.(map[string]any)
	if !ok {
		return false
	}
	_, steering := m["steering"].([]any)
	_, followUps := m["followUps"].([]any)
	return steering && followUps
}
func LiveSessionSummary(v any) bool {
	if !IsSessionSummary(v) {
		return false
	}
	_, ok := stringValue(v, "activeSessionId")
	return ok
}
func ValidatedSessionValues(data any) ([]json.RawMessage, bool) {
	m, ok := data.(map[string]any)
	if !ok {
		return nil, false
	}
	sessions, ok := m["sessions"].([]any)
	if !ok {
		return nil, false
	}
	rows := make([]json.RawMessage, 0, len(sessions))
	for _, session := range sessions {
		if !IsSessionSummary(session) {
			return nil, false
		}
		encoded, e := json.Marshal(session)
		if e != nil {
			return nil, false
		}
		rows = append(rows, encoded)
	}
	return rows, true
}
func SessionSummaryFromValue(value any) (SessionSummary, bool) {
	if !IsSessionSummary(value) {
		return SessionSummary{}, false
	}
	id, _ := stringValue(value, "id")
	sessionID, _ := stringValue(value, "sessionId")
	name, _ := stringValue(value, "sessionName")
	lifecycle, _ := stringValue(value, "lifecycle")
	activity, _ := stringValue(value, "activity")
	modified, _ := stringValue(value, "modified")
	activeID, _ := stringValue(value, "activeSessionId")
	messages, _ := numberAt(value, "messageCount")
	clients, _ := numberAt(value, "attachedClients")
	model := ""
	if provider, ok := stringValue(value, "model.provider"); ok {
		if modelID, ok := stringValue(value, "model.id"); ok {
			model = provider + "/" + modelID
		}
	}
	return SessionSummary{ID: id, SessionID: sessionID, SessionName: name, Lifecycle: lifecycle, Activity: activity, Modified: modified, Model: model, MessageCount: messages, AttachedClients: clients, ActiveSessionID: activeID}, true
}
func GetSessionSummaries(data any) ([]SessionSummary, bool) {
	m, ok := data.(map[string]any)
	if !ok {
		return nil, false
	}
	values, ok := m["sessions"].([]any)
	if !ok {
		return nil, false
	}
	rows := make([]SessionSummary, 0, len(values))
	for _, value := range values {
		summary, ok := SessionSummaryFromValue(value)
		if !ok {
			return nil, false
		}
		rows = append(rows, summary)
	}
	return rows, true
}
func FormatSessionDisplayID(id string) string {
	normalized := normalizeSessionID(id)
	if isHex(normalized) {
		return tail(normalized, displayIDLength)
	}
	return tail(id, displayIDLength)
}
func MatchesSessionIDSuffix(candidate, suffix string) bool {
	normalizedCandidate := normalizeSessionID(candidate)
	normalizedSuffix := normalizeSessionID(suffix)
	return isHex(normalizedCandidate) && isHex(normalizedSuffix) && strings.HasSuffix(normalizedCandidate, normalizedSuffix)
}
func normalizeSessionID(id string) string { return strings.ToLower(strings.ReplaceAll(id, "-", "")) }
func isHex(value string) bool {
	if value == "" {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
func tail(value string, length int) string {
	runes := []rune(value)
	if len(runes) > length {
		return string(runes[len(runes)-length:])
	}
	return value
}
func FormatSessionAge(modified *string, nowMS uint64) string {
	if modified == nil {
		return ""
	}
	timestamp, ok := ParseISOMs(*modified)
	if !ok {
		return ""
	}
	var seconds uint64
	if timestamp >= 0 && nowMS > uint64(timestamp) {
		seconds = (nowMS - uint64(timestamp)) / 1000
	}
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	minutes := seconds / 60
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	hours := minutes / 60
	if hours < 24 {
		return fmt.Sprintf("%dh", hours)
	}
	days := hours / 24
	if days < 7 {
		return fmt.Sprintf("%dd", days)
	}
	weeks := days / 7
	if weeks < 52 {
		return fmt.Sprintf("%dw", weeks)
	}
	return fmt.Sprintf("%dy", weeks/52)
}
func ParseISOMs(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	date, rest, ok := strings.Cut(text, "T")
	if !ok {
		return 0, false
	}
	var clock string
	var offsetMS int64
	if strings.HasSuffix(rest, "Z") {
		clock = strings.TrimSuffix(rest, "Z")
	} else {
		index := strings.LastIndexAny(rest[1:], "+-")
		if index < 0 {
			return 0, false
		}
		index++
		var parsed bool
		offsetMS, parsed = parseOffset(rest[index:])
		if !parsed {
			return 0, false
		}
		clock = rest[:index]
	}
	year, month, day, ok := parseDateParts(date)
	if !ok {
		return 0, false
	}
	hour, minute, second, millis, ok := parseTimeParts(clock)
	if !ok {
		return 0, false
	}
	days, ok := types.DaysFromCivil(year, month, day)
	if !ok {
		return 0, false
	}
	ms := days*86_400_000 + int64(hour)*3_600_000 + int64(minute)*60_000 + int64(second)*1_000 + int64(millis) - offsetMS
	if ms < 0 {
		return 0, false
	}
	return ms, true
}
func parseDateParts(date string) (int64, uint32, uint32, bool) {
	parts := strings.Split(date, "-")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	year, e := strconv.ParseInt(parts[0], 10, 64)
	if e != nil {
		return 0, 0, 0, false
	}
	month, e := strconv.ParseUint(parts[1], 10, 32)
	if e != nil || month < 1 || month > 12 {
		return 0, 0, 0, false
	}
	day, e := strconv.ParseUint(parts[2], 10, 32)
	if e != nil || day < 1 || day > 31 {
		return 0, 0, 0, false
	}
	return year, uint32(month), uint32(day), true
}
func parseTimeParts(value string) (uint32, uint32, uint32, uint32, bool) {
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return 0, 0, 0, 0, false
	}
	hour, e := strconv.ParseUint(parts[0], 10, 32)
	if e != nil {
		return 0, 0, 0, 0, false
	}
	minute, e := strconv.ParseUint(parts[1], 10, 32)
	if e != nil {
		return 0, 0, 0, 0, false
	}
	secondText := parts[2]
	var millis uint64
	if base, fraction, ok := strings.Cut(secondText, "."); ok {
		secondText = base
		digits := []rune(fraction)
		if len(digits) > 3 {
			digits = digits[:3]
		}
		fractionText := string(digits)
		if fractionText == "" {
			return 0, 0, 0, 0, false
		}
		value, e := strconv.ParseUint(fractionText, 10, 32)
		if e != nil {
			return 0, 0, 0, 0, false
		}
		switch len(digits) {
		case 1:
			millis = value * 100
		case 2:
			millis = value * 10
		case 3:
			millis = value
		}
	}
	second, e := strconv.ParseUint(secondText, 10, 32)
	if e != nil || hour > 23 || minute > 59 || second > 59 {
		return 0, 0, 0, 0, false
	}
	return uint32(hour), uint32(minute), uint32(second), uint32(millis), true
}
func parseOffset(value string) (int64, bool) {
	if len(value) == 0 || (value[0] != '+' && value[0] != '-') {
		return 0, false
	}
	sign := int64(1)
	if value[0] == '-' {
		sign = -1
	}
	parts := strings.Split(value[1:], ":")
	if len(parts) > 2 {
		return 0, false
	}
	hours, e := strconv.ParseInt(parts[0], 10, 64)
	if e != nil {
		return 0, false
	}
	minutes := int64(0)
	if len(parts) == 2 {
		minutes, e = strconv.ParseInt(parts[1], 10, 64)
		if e != nil {
			return 0, false
		}
	}
	return sign * (hours*3_600_000 + minutes*60_000), true
}
func FormatSessionListTable(sessions []SessionSummary) string {
	now := uint64(time.Now().UnixMilli())
	return formatSessionListTableAt(sessions, now)
}
func formatSessionListTableAt(sessions []SessionSummary, now uint64) string {
	sorted := append([]SessionSummary(nil), sessions...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].listStatusOrder() < sorted[j].listStatusOrder() })
	rows := make([][]string, 0, len(sorted))
	for _, session := range sorted {
		modified := session.Modified
		rows = append(rows, []string{session.SessionName, FormatSessionDisplayID(session.ID), session.listStatus(), FormatSessionAge(&modified, now), session.Model, strconv.FormatUint(session.MessageCount, 10), strconv.FormatUint(session.AttachedClients, 10)})
	}
	return formatSessionTable([]string{"name", "id", "status", "age", "model", "messages", "clients"}, rows)
}
func formatSessionTable(headers []string, rows [][]string) string {
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = displayWidth(h)
	}
	for _, row := range rows {
		for i, cell := range row {
			if width := displayWidth(cell); width > widths[i] {
				widths[i] = width
			}
		}
	}
	render := func(row []string) string {
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = cell + strings.Repeat(" ", widths[i]-displayWidth(cell))
		}
		return strings.Join(cells, "  ")
	}
	lines := []string{render(headers)}
	for _, row := range rows {
		lines = append(lines, render(row))
	}
	return strings.Join(lines, "\n")
}
func displayWidth(value string) int {
	width := 0
	for len(value) > 0 {
		r, size := utf8.DecodeRuneInString(value)
		value = value[size:]
		if r == utf8.RuneError && size == 1 {
			width++
			continue
		}
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if isWideRune(r) {
			width += 2
		} else {
			width++
		}
	}
	return width
}
func isWideRune(r rune) bool {
	return r >= 0x1100 && (r <= 0x115f || r == 0x2329 || r == 0x232a || (r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) || (r >= 0xac00 && r <= 0xd7a3) || (r >= 0xf900 && r <= 0xfaff) || (r >= 0xfe10 && r <= 0xfe19) || (r >= 0xfe30 && r <= 0xfe6f) || (r >= 0xff00 && r <= 0xff60) || (r >= 0xffe0 && r <= 0xffe6) || (r >= 0x1f300 && r <= 0x1faff) || (r >= 0x20000 && r <= 0x3fffd))
}
func FormatSessionsTable(sessions []map[string]any) string {
	summaries := make([]SessionSummary, 0, len(sessions))
	for _, session := range sessions {
		summary, ok := SessionSummaryFromValue(session)
		if !ok {
			return ""
		}
		summaries = append(summaries, summary)
	}
	return FormatSessionListTable(summaries)
}
