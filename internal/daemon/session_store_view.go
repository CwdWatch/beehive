package daemon

import (
	"encoding/json"
	"strings"
	"time"
)

// MessageWindowScalars summarizes the active branch without retaining another transcript copy.
type TranscriptPageRows struct {
	Messages     []json.RawMessage
	FirstEntryID *string
	LastEntryID  *string
	More         bool
}
type TranscriptPage struct {
	From   string
	Before *string
	After  *string
	Until  *string
	Limit  int
}

type MessageWindowScalars struct {
	LastTimestampMS *uint64
	MessageCount    int
}

func rawObject(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	return m
}
func rawStringValue(raw json.RawMessage) string   { var s string; _ = json.Unmarshal(raw, &s); return s }
func messageRoleValue(raw json.RawMessage) string { return rawStringValue(rawObject(raw)["role"]) }
func messageTimestampValue(raw json.RawMessage) *uint64 {
	var n uint64
	if json.Unmarshal(rawObject(raw)["timestamp"], &n) != nil {
		return nil
	}
	return &n
}
func entryMessageRaw(e SessionEntry) (json.RawMessage, bool) {
	if e.Type != "message" {
		return nil, false
	}
	m, ok := e.Fields["message"]
	return m, ok
}

// BranchContains reports whether an ID is on the active parent chain.
func (s *SessionFile) BranchContains(id string) bool {
	for _, e := range s.Branch() {
		if e.ID == id {
			return true
		}
	}
	return false
}

// BranchBridged bridges missing parent IDs to the preceding persisted row for accounting.
func (s *SessionFile) BranchBridged() []SessionEntry {
	current := s.LeafID
	seen := map[string]bool{}
	out := []SessionEntry{}
	for current != "" && !seen[current] {
		seen[current] = true
		e, ok := s.Entry(current)
		if !ok {
			break
		}
		out = append(out, e)
		if e.ParentID != nil {
			if _, ok := s.Entry(*e.ParentID); ok {
				current = *e.ParentID
				continue
			}
			if i, ok := s.byID[e.ID]; ok && i > 0 {
				current = s.Entries[i-1].ID
				continue
			}
		}
		break
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// SessionName reads the latest nonblank session_info name on the active branch.
func (s *SessionFile) SessionName() *string {
	branch := s.Branch()
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type != "session_info" {
			continue
		}
		name := strings.TrimSpace(rawStringValue(branch[i].Fields["name"]))
		if name != "" {
			return &name
		}
		return nil
	}
	return nil
}

// SessionState reads the latest lifecycle status on the active branch.
func (s *SessionFile) SessionState() *string {
	branch := s.Branch()
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type != "session_state" {
			continue
		}
		status := rawStringValue(rawObject(branch[i].Fields["state"])["status"])
		if status != "" {
			return &status
		}
	}
	return nil
}

// CompactionCount counts compaction markers on the active ancestry.
func (s *SessionFile) CompactionCount() int {
	n := 0
	for _, e := range s.Branch() {
		if e.Type == "compaction" {
			n++
		}
	}
	return n
}

// ScanMessageScalars counts active-branch messages and returns the last stored timestamp.
func (s *SessionFile) ScanMessageScalars() MessageWindowScalars {
	var result MessageWindowScalars
	for _, e := range s.Branch() {
		raw, ok := entryMessageRaw(e)
		if !ok {
			continue
		}
		result.MessageCount++
		if ts := messageTimestampValue(raw); ts != nil {
			result.LastTimestampMS = ts
		}
	}
	return result
}

// MessageCount counts message entries on the active branch.
func (s *SessionFile) MessageCount() int { return s.ScanMessageScalars().MessageCount }

// FirstMessage returns the first user message text on the active branch.
func (s *SessionFile) FirstMessage() *string {
	for _, e := range s.Entries {
		raw, ok := entryMessageRaw(e)
		if !ok || messageRoleValue(raw) != "user" {
			continue
		}
		text := messageContentText(rawObject(raw)["content"])
		if text != "" {
			return &text
		}
	}
	return nil
}

func messageContentText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(block.Text)
		}
	}
	return b.String()
}

// HasUserContent reports whether the active branch carries user-role messages.
func (s *SessionFile) HasUserContent() bool {
	contentTypes := map[string]bool{"message": true, "custom_message": true, "custom": true, "model_change": true, "thinking_level_change": true, "service_tier_change": true, "session_info": true, "label": true, "compaction": true, "branch_summary": true}
	content := []string{}
	for _, e := range s.Entries {
		if contentTypes[e.Type] {
			content = append(content, e.Type)
		}
	}
	start := 0
	if start < len(content) && content[start] == "model_change" {
		start++
	}
	if start < len(content) && content[start] == "thinking_level_change" {
		start++
	}
	if start < len(content) && content[start] == "service_tier_change" {
		start++
	}
	return len(content) > start
}

// ToolCallCount counts tool-call blocks in active assistant messages.
func (s *SessionFile) ToolCallCount() uint64 {
	var count uint64
	for _, e := range s.Branch() {
		raw, ok := entryMessageRaw(e)
		if !ok || messageRoleValue(raw) != "assistant" {
			continue
		}
		var m map[string]json.RawMessage
		_ = json.Unmarshal(raw, &m)
		var blocks []struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(m["content"], &blocks)
		for _, block := range blocks {
			if block.Type == "toolCall" {
				count++
			}
		}
	}
	return count
}

// LastUserPromptMS returns the timestamp of the newest user message on the active branch.
func (s *SessionFile) LastUserPromptMS() *uint64 {
	branch := s.Branch()
	for i := len(branch) - 1; i >= 0; i-- {
		raw, ok := entryMessageRaw(branch[i])
		if ok && messageRoleValue(raw) == "user" {
			return messageTimestampValue(raw)
		}
	}
	return nil
}

// HasThinkingLevel reports whether a thinking-level change appears on the active branch.
func (s *SessionFile) HasThinkingLevel() bool {
	for _, e := range s.Branch() {
		if e.Type == "thinking_level_change" {
			return true
		}
	}
	return false
}

// HasServiceTier reports whether a service-tier change appears on the active branch.
func (s *SessionFile) HasServiceTier() bool {
	for _, e := range s.Branch() {
		if e.Type == "service_tier_change" {
			return true
		}
	}
	return false
}

// CompactedMessages returns the context transcript, using the latest compaction cut.
func (s *SessionFile) CompactedMessages() []json.RawMessage {
	branch := s.Branch()
	latest := -1
	for i, e := range branch {
		if e.Type == "compaction" {
			latest = i
		}
	}
	out := []json.RawMessage{}
	if latest < 0 {
		for _, e := range branch {
			if m, ok := wireMessage(e); ok {
				out = append(out, m)
			}
		}
		return out
	}
	compaction := branch[latest]
	cut := rawStringValue(compaction.Fields["firstKeptEntryId"])
	keeping := cut == ""
	retained := 0
	for _, e := range branch[:latest] {
		if !keeping && e.ID == cut {
			keeping = true
		}
		if keeping && entryBearsMessage(e) {
			retained++
		}
	}
	out = append(out, compactionSummary(compaction, retained))
	keeping = cut == ""
	for _, e := range branch[:latest] {
		if !keeping && e.ID == cut {
			keeping = true
		}
		if keeping {
			if m, ok := wireMessage(e); ok {
				out = append(out, m)
			}
		}
	}
	for _, e := range branch[latest+1:] {
		if m, ok := wireMessage(e); ok {
			out = append(out, m)
		}
	}
	return out
}

func wireMessage(e SessionEntry) (json.RawMessage, bool) {
	if e.Type == "message" {
		m, ok := e.Fields["message"]
		return m, ok
	}
	if e.Type != "custom_message" {
		return nil, false
	}
	m := make(map[string]json.RawMessage, len(e.Fields)+2)
	for k, v := range e.Fields {
		m[k] = v
	}
	m["role"], _ = json.Marshal("custom")
	m["timestamp"], _ = json.Marshal(e.Timestamp)
	b, err := json.Marshal(m)
	return b, err == nil
}
func entryBearsMessage(e SessionEntry) bool {
	if e.Type == "message" {
		_, ok := e.Fields["message"]
		return ok
	}
	return e.Type == "custom_message"
}
func compactionSummary(e SessionEntry, retained int) json.RawMessage {
	var fields map[string]json.RawMessage
	fields = map[string]json.RawMessage{}
	fields["role"], _ = json.Marshal("compactionSummary")
	fields["summary"] = e.Fields["summary"]
	if len(fields["summary"]) == 0 {
		fields["summary"] = json.RawMessage(`""`)
	}
	fields["tokensBefore"] = e.Fields["tokensBefore"]
	if len(fields["tokensBefore"]) == 0 {
		fields["tokensBefore"] = json.RawMessage("0")
	}
	fields["retainedMessageCount"], _ = json.Marshal(retained)
	for _, key := range []string{"customInstructions", "harnessDigest", "harnessStateFingerprint"} {
		if v, ok := e.Fields[key]; ok {
			fields[key] = v
		}
	}
	fields["timestamp"], _ = json.Marshal(isoTimestampMS(e.Timestamp))
	b, _ := json.Marshal(fields)
	return b
}
func isoTimestampMS(timestamp string) uint64 {
	t, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return 0
	}
	return uint64(t.UnixMilli())
}

// TranscriptPage returns a bounded display slice with compactions represented in place.
func (s *SessionFile) TranscriptPage(page TranscriptPage) *TranscriptPageRows {
	branch := s.Branch()
	rows := []transcriptDisplayRow{}
	for _, e := range branch {
		if e.Type == "compaction" {
			rows = append(rows, transcriptDisplayRow{e.ID, compactionSummary(e, 0)})
			continue
		}
		if m, ok := wireMessage(e); ok {
			rows = append(rows, transcriptDisplayRow{e.ID, m})
		}
	}
	limit := page.Limit
	if limit < 0 {
		limit = 0
	}
	start, end := 0, len(rows)
	if page.From == "start" {
		if page.After != nil {
			for i, r := range rows {
				if r.id == *page.After {
					start = i + 1
					break
				}
			}
		}
		if page.Until != nil {
			for i, r := range rows {
				if r.id == *page.Until {
					end = i
					break
				}
			}
		}
		end = start + limit
		if end > len(rows) {
			end = len(rows)
		}
	} else {
		if page.Before != nil {
			for i, r := range rows {
				if r.id == *page.Before {
					end = i
					break
				}
			}
		}
		start = end - limit
		if start < 0 {
			start = 0
		}
	}
	if start > end {
		start = end
	}
	if start > 0 && start < len(rows) {
		start = settleTranscriptCut(rows, start)
	}
	if end > 0 && end < len(rows) {
		end = settleTranscriptCut(rows, end)
	}
	selected := rows[start:end]
	out := &TranscriptPageRows{Messages: make([]json.RawMessage, 0, len(selected)), More: start > 0 || end < len(rows)}
	if len(selected) > 0 {
		a, b := selected[0].id, selected[len(selected)-1].id
		out.FirstEntryID = &a
		out.LastEntryID = &b
	}
	for _, r := range selected {
		out.Messages = append(out.Messages, r.message)
	}
	return out
}

type transcriptDisplayRow struct {
	id      string
	message json.RawMessage
}

func settleTranscriptCut(rows []transcriptDisplayRow, cut int) int {
	for cut > 0 && cut < len(rows) {
		role := messageRoleValue(rows[cut].message)
		if role != "toolResult" && role != "custom" {
			break
		}
		cut--
	}
	type pair struct{ call, result int }
	pending := map[string][]int{}
	pairs := []pair{}
	for i, row := range rows {
		var m map[string]json.RawMessage
		_ = json.Unmarshal(row.message, &m)
		switch rawStringValue(m["role"]) {
		case "assistant":
			var blocks []map[string]json.RawMessage
			_ = json.Unmarshal(m["content"], &blocks)
			for _, b := range blocks {
				if rawStringValue(b["type"]) == "toolCall" {
					id := rawStringValue(b["id"])
					pending[id] = append(pending[id], i)
				}
			}
		case "toolResult":
			id := rawStringValue(m["toolCallId"])
			stack := pending[id]
			if len(stack) > 0 {
				pairs = append(pairs, pair{stack[len(stack)-1], i})
				pending[id] = stack[:len(stack)-1]
			}
		}
	}
	for i := len(pairs) - 1; i >= 0; i-- {
		p := pairs[i]
		if p.call < cut && p.result >= cut {
			cut = p.call
		}
	}
	return cut
}
