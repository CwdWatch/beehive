package daemon

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

// MessageWindowScalars summarizes the active branch without retaining another transcript copy.
type TranscriptPageRows struct {
	Messages     []json.RawMessage `json:"messages"`
	FirstEntryID *string           `json:"firstEntryId,omitempty"`
	LastEntryID  *string           `json:"lastEntryId,omitempty"`
	More         bool              `json:"more"`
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
func entryMessageRaw(e SessionStoreEntry) (json.RawMessage, bool) {
	if e.Type != "message" {
		return nil, false
	}
	m, ok := e.Fields["message"]
	return m, ok
}

// BranchContains reports whether an ID is on the active parent chain.
func (s *SessionFile) BranchContains(id string) bool {
	for _, e := range s.BranchView() {
		if e.ID == id {
			return true
		}
	}
	return false
}

// BranchBridged bridges missing parent IDs to the preceding persisted row for accounting.
func (s *SessionFile) BranchBridged() []SessionStoreEntry {
	current := s.LeafID
	seen := map[string]bool{}
	out := []SessionStoreEntry{}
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
	if w, ok := s.windowView(); ok && w.Name != nil {
		return w.Name
	}
	branch := s.BranchView()
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type == "session_info" {
			name := strings.TrimSpace(rawStringValue(branch[i].Fields["name"]))
			if name != "" {
				return &name
			}
			return nil
		}
	}
	return nil
}

// SessionState reads the latest lifecycle status on the active branch.
func (s *SessionFile) SessionState() *string {
	if w, ok := s.windowView(); ok && w.State != nil {
		return w.State
	}
	branch := s.BranchView()
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type != "session_state" {
			continue
		}
		status := rawStringValue(rawObject(branch[i].Fields["state"])["status"])
		if status == "hidden" || status == "sleep" {
			status = "archived"
		}
		if status != "" {
			return &status
		}
	}
	return nil
}

// CompactionCount counts compaction markers on the active ancestry.
func (s *SessionFile) CompactionCount() int {
	n := 0
	w, windowed := s.windowView()
	if windowed {
		n = w.CompactionCount
	}
	start := 0
	if windowed {
		start = w.LoadedEntries
		if start < 0 {
			start = 0
		}
		if start > len(s.Entries) {
			start = len(s.Entries)
		}
	}
	for _, e := range s.Entries[start:] {
		if e.Type == "compaction" {
			n++
		}
	}
	return n
}

// ScanMessageScalars counts active-branch messages and returns the last stored timestamp.
func (s *SessionFile) ScanMessageScalars() MessageWindowScalars {
	result := MessageWindowScalars{}
	for _, row := range s.displayRows() {
		result.MessageCount++
		if ts := messageTimestampValue(row.message); ts != nil {
			result.LastTimestampMS = ts
		}
	}
	if w, ok := s.windowView(); ok {
		for _, count := range w.DisplayRows {
			result.MessageCount += count
		}
		if result.LastTimestampMS == nil {
			result.LastTimestampMS = w.LastTimestampMS
		}
	}
	return result
}

// MessageCount counts message entries on the active branch.
func (s *SessionFile) MessageCount() int { return s.WindowedMessageCount() }

// FirstMessage returns the first user message text on the active branch.
func (s *SessionFile) FirstMessage() *string {
	if w, ok := s.windowView(); ok {
		return w.FirstMessage
	}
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
	if window, ok := s.windowView(); ok {
		count = window.OlderToolCalls
	}
	for _, e := range s.BranchView() {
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
func (s *SessionFile) LastUserPromptMS() *uint64 { return s.LastUserPromptTimestamp() }

// HasThinkingLevel reports whether a thinking-level change appears on the active branch.
func (s *SessionFile) HasThinkingLevel() bool {
	if w, ok := s.windowView(); ok && w.HasThinkingLevel {
		return true
	}
	for _, e := range s.BranchView() {
		if e.Type == "thinking_level_change" {
			return true
		}
	}
	return false
}

// HasServiceTier reports whether a service-tier change appears on the active branch.
func (s *SessionFile) HasServiceTier() bool {
	if w, ok := s.windowView(); ok && w.HasServiceTier {
		return true
	}
	for _, e := range s.BranchView() {
		if e.Type == "service_tier_change" {
			return true
		}
	}
	return false
}

// CompactedMessages returns the context transcript, using the latest compaction cut.
func (s *SessionFile) CompactedMessages() []json.RawMessage {
	branch := s.BranchView()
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

func wireMessage(e SessionStoreEntry) (json.RawMessage, bool) {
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
func entryBearsMessage(e SessionStoreEntry) bool {
	if e.Type == "message" {
		_, ok := e.Fields["message"]
		return ok
	}
	return e.Type == "custom_message"
}
func compactionSummary(e SessionStoreEntry, retained int) json.RawMessage {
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
func (s *SessionFile) displayRows() []transcriptDisplayRow {
	branch := s.BranchView()
	rows := []transcriptDisplayRow{}
	for i, e := range branch {
		if e.Type == "compaction" {
			cut := rawStringValue(e.Fields["firstKeptEntryId"])
			retained := 0
			counting := cut == ""
			for j := 0; j < i; j++ {
				if !counting && branch[j].ID == cut {
					counting = true
				}
				if counting && entryBearsMessage(branch[j]) {
					retained++
				}
			}
			rows = append(rows, transcriptDisplayRow{e.ID, compactionSummary(e, retained)})
			continue
		}
		if m, ok := wireMessage(e); ok {
			rows = append(rows, transcriptDisplayRow{e.ID, m})
		}
	}
	return rows
}
func indexDisplayRow(rows []transcriptDisplayRow, id string) int {
	for i, row := range rows {
		if row.id == id {
			return i
		}
	}
	return -1
}
func continuesTranscriptRun(message json.RawMessage) bool {
	role := messageRoleValue(message)
	return role == "toolResult" || role == "custom"
}

func (s *SessionFile) TranscriptPage(page TranscriptPage) *TranscriptPageRows {
	rows := s.displayRows()
	selected := []transcriptDisplayRow{}
	more := false
	limit := page.Limit
	if limit < 0 {
		limit = 0
	}
	if page.From == "start" {
		after := -1
		if page.After != nil {
			after = indexDisplayRow(rows, *page.After)
			if after < 0 {
				return nil
			}
		}
		until := len(rows)
		if page.Until != nil {
			until = indexDisplayRow(rows, *page.Until)
			if until < 0 {
				return nil
			}
		}
		if after > until {
			return nil
		}
		first := after + 1
		available := until - first
		if available < 0 {
			available = 0
		}
		if available <= limit {
			selected = append(selected, rows[first:until]...)
		} else if limit > 0 {
			contextStart := first - limit
			if contextStart < 0 {
				contextStart = 0
			}
			sliceEnd := first + 2*limit + 1
			if sliceEnd > until {
				sliceEnd = until
			}
			slice := append([]transcriptDisplayRow(nil), rows[contextStart:sliceEnd]...)
			pageStart := first - contextStart
			cut := settleTranscriptCut(slice, pageStart+limit)
			if cut > pageStart {
				selected = append(selected, slice[pageStart:cut]...)
				more = true
			} else {
				selected = append(selected, rows[first:until]...)
			}
		} else {
			more = true
		}
	} else {
		before := len(rows)
		sentinel := false
		if page.Before != nil {
			before = indexDisplayRow(rows, *page.Before)
			if before < 0 {
				return nil
			}
			sentinel = true
		}
		slice := []transcriptDisplayRow{}
		from := before - 1
		if sentinel {
			slice = append(slice, rows[before])
		}
		take := limit
		for i := from; i >= 0 && take > 0; i-- {
			slice = append(slice, rows[i])
			take--
		}
		for len(slice) > 0 && continuesTranscriptRun(slice[len(slice)-1].message) {
			i := from - len(slice) + 1
			if i < 0 {
				break
			}
			slice = append(slice, rows[i])
		}
		pageRows := len(slice) - boolInt(sentinel)
		contextRows := 0
		for i := from - len(slice) + 1; i >= 0 && contextRows < limit; i-- {
			slice = append(slice, rows[i])
			contextRows++
		}
		olderRemain := from-len(slice)+1 >= 0
		for i, j := 0, len(slice)-1; i < j; i, j = i+1, j-1 {
			slice[i], slice[j] = slice[j], slice[i]
		}
		cut := settleTranscriptCut(slice, len(slice)-contextRows-pageRows)
		if cut < 0 {
			cut = 0
		}
		if cut > pageRows+contextRows {
			cut = pageRows + contextRows
		}
		end := len(slice) - boolInt(sentinel)
		selected = append(selected, slice[cut:end]...)
		more = cut > 0 || olderRemain
		if _, ok := s.windowView(); ok {
			more = true
		}
	}
	out := &TranscriptPageRows{Messages: make([]json.RawMessage, 0, len(selected)), More: more}
	if len(selected) > 0 {
		first, last := selected[0].id, selected[len(selected)-1].id
		out.FirstEntryID = &first
		out.LastEntryID = &last
	}
	for _, row := range selected {
		out.Messages = append(out.Messages, row.message)
	}
	return out
}
func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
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

// SessionMessages contains an indexed filtered transcript slice.
type SessionMessages struct {
	Rows  []SessionMessageRow `json:"rows"`
	Total int                 `json:"total"`
}
type SessionMessageRow struct {
	Index   int             `json:"index"`
	ID      string          `json:"id"`
	Message json.RawMessage `json:"message"`
}

// Entries returns all loaded rows in physical order.
func (s *SessionFile) LoadedEntries() []SessionStoreEntry { return s.Entries }

// LookupEntry returns the row with id.
func (s *SessionFile) LookupEntry(id string) (SessionStoreEntry, bool) { return s.Entry(id) }

// ActiveLeafID returns the currently selected leaf ID, or nil for an empty session.
func (s *SessionFile) ActiveLeafID() *string {
	if s.LeafID == "" {
		return nil
	}
	id := s.LeafID
	return &id
}

// SessionID returns the persisted header id.
func (s *SessionFile) SessionID() string { return s.Header.ID }

// RLMDepth returns the header's depth if it fits the runtime's uint32 range.
func (s *SessionFile) RLMDepth() *uint32 {
	if s.Header.RLMDepth == nil || *s.Header.RLMDepth > uint64(^uint32(0)) {
		return nil
	}
	n := uint32(*s.Header.RLMDepth)
	return &n
}

// WarningShownRow recognizes the durable once-per-lifecycle warning marker.
func WarningShownRow(e SessionStoreEntry) bool {
	if e.Type != "custom" || rawStringValue(e.Fields["customType"]) != "anthropic_subscription_warning_shown" {
		return false
	}
	return string(rawObject(e.Fields["data"])["shown"]) == "true"
}

// AnthropicWarningShown reports whether the active branch contains the warning marker.
func (s *SessionFile) AnthropicWarningShown() bool {
	if window, ok := s.windowView(); ok && window.AnthropicWarningShown {
		return true
	}
	for _, entry := range s.BranchView() {
		if WarningShownRow(entry) {
			anthropicWarningViews.Store(s, true)
			return true
		}
	}
	value, _ := anthropicWarningViews.Load(s)
	shown, _ := value.(bool)
	return shown
}

var anthropicWarningViews sync.Map

// HydrateAnthropicWarningFlag records the active branch's durable warning marker.
func (s *SessionFile) HydrateAnthropicWarningFlag() bool {
	shown := false
	if window, ok := s.windowView(); ok {
		shown = window.AnthropicWarningShown
	}
	if !shown {
		for _, entry := range s.BranchView() {
			if WarningShownRow(entry) {
				shown = true
				break
			}
		}
	}
	anthropicWarningViews.Store(s, shown)
	return shown
}

// RecordAnthropicWarningShown updates the view after the marker has been durably persisted.
func (s *SessionFile) RecordAnthropicWarningShown() { anthropicWarningViews.Store(s, true) }

// SessionMessages returns the requested offset/limit slice of matching active-branch messages.
func (s *SessionFile) SessionMessages(start int64, limit int, keepRole func(string) bool) SessionMessages {
	type item struct {
		id      string
		message json.RawMessage
	}
	items := []item{}
	for _, e := range s.BranchView() {
		var m json.RawMessage
		var ok bool
		if e.Type == "compaction" {
			m = compactionSummary(e, 0)
			ok = true
		} else {
			m, ok = wireMessage(e)
		}
		if !ok {
			continue
		}
		role := messageRoleValue(m)
		if keepRole == nil || keepRole(role) {
			items = append(items, item{e.ID, m})
		}
	}
	total := len(items)
	offset := int(start)
	if start < 0 {
		offset = total + offset
		if offset < 0 {
			offset = 0
		}
	}
	if offset > total {
		offset = total
	}
	end := total
	if limit >= 0 && offset+limit < end {
		end = offset + limit
	}
	rows := make([]SessionMessageRow, 0, end-offset)
	for i := offset; i < end; i++ {
		rows = append(rows, SessionMessageRow{Index: i, ID: items[i].id, Message: items[i].message})
	}
	return SessionMessages{Rows: rows, Total: total}
}

// IntoReply encodes the protocol reply and omits image payload data.
func (m SessionMessages) IntoReply() (json.RawMessage, error) {
	b, err := json.Marshal(struct {
		Messages []SessionMessageRow `json:"messages"`
		Total    int                 `json:"total"`
	}{m.Rows, m.Total})
	return b, err
}

// CompileRoleFilter builds an OR matcher for glob role patterns.
func CompileRoleFilter(patterns []string) (func(string) bool, error) {
	for _, pattern := range patterns {
		if _, err := path.Match(pattern, ""); err != nil {
			return nil, fmt.Errorf("invalid role glob %q: %w", pattern, err)
		}
	}
	return func(role string) bool {
		for _, pattern := range patterns {
			matched, _ := path.Match(pattern, role)
			if matched {
				return true
			}
		}
		return false
	}, nil
}

// BranchRoleCounts returns display message counts keyed by role.
func (s *SessionFile) BranchRoleCounts() map[string]int {
	counts := map[string]int{}
	for _, e := range s.BranchView() {
		var m json.RawMessage
		var ok bool
		if e.Type == "compaction" {
			m = compactionSummary(e, 0)
			ok = true
		} else {
			m, ok = wireMessage(e)
		}
		if ok {
			counts[messageRoleValue(m)]++
		}
	}
	return counts
}

// SortedBranchRoles provides deterministic role-count inspection.
func (s *SessionFile) SortedBranchRoles() []string {
	counts := s.BranchRoleCounts()
	roles := make([]string, 0, len(counts))
	for role := range counts {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	return roles
}

// CompactionClockState restores the newest active-time checkpoint on the branch.
func (s *SessionFile) CompactionClockState() (uint64, *string) {
	branch := s.BranchView()
	for i := len(branch) - 1; i >= 0; i-- {
		e := branch[i]
		if e.Type == "compaction" {
			id := e.ID
			return 0, &id
		}
		if e.Type == "session_work_clock" {
			var ms uint64
			_ = json.Unmarshal(e.Fields["activeMsSinceCompaction"], &ms)
			epoch := rawStringValue(e.Fields["compactionEpoch"])
			if epoch == "" {
				return ms, nil
			}
			return ms, &epoch
		}
	}
	return 0, nil
}

// LastUserPromptTimestamp returns the newest prompt's timestamp in milliseconds.
func (s *SessionFile) LastUserPromptTimestamp() *uint64 {
	branch := s.BranchView()
	for i := len(branch) - 1; i >= 0; i-- {
		raw, ok := entryMessageRaw(branch[i])
		if !ok || messageRoleValue(raw) != "user" {
			continue
		}
		if ts := messageTimestampValue(raw); ts != nil {
			return ts
		}
		stamp := rawStringValue(rawObject(raw)["timestamp"])
		if t, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			ms := uint64(t.UnixMilli())
			if ms > 0 {
				return &ms
			}
		}
		return nil
	}
	if window, ok := s.windowView(); ok {
		return window.LastUserPromptMS
	}
	return nil
}

// SessionWindowView contains the discarded-prefix summary needed by a retained session view.
// The loader installs this metadata after validating its window snapshot.
type SessionWindowView struct {
	LoadedEntries         int
	RetainedIDs           map[string]bool
	MessageCount          int
	FirstMessage          *string
	CompactionCount       int
	HasThinkingLevel      bool
	HasServiceTier        bool
	Model                 *[2]string
	BoundaryModel         *[2]string
	ThinkingLevel         string
	ServiceTier           json.RawMessage
	DisplayRows           map[string]int
	LastTimestampMS       *uint64
	OlderToolCalls        uint64
	OlderPathStats        json.RawMessage
	AnthropicWarningShown bool
	LastUserPromptMS      *uint64
	Name                  *string
	State                 *string
}

var sessionWindowViews sync.Map // map[*SessionFile]SessionWindowView

// SetWindowView installs validated retained-prefix metadata for a store.
func (s *SessionFile) SetWindowView(window SessionWindowView) { sessionWindowViews.Store(s, window) }

// ClearWindowView removes window metadata after the store is fully hydrated.
func (s *SessionFile) ClearWindowView() {
	sessionWindowViews.Delete(s)
	anthropicWarningViews.Delete(s)
}
func (s *SessionFile) windowView() (SessionWindowView, bool) {
	value, ok := sessionWindowViews.Load(s)
	if !ok {
		return SessionWindowView{}, false
	}
	window, ok := value.(SessionWindowView)
	return window, ok
}

// BranchView returns the active branch restricted to a retained window when one is installed.
func (s *SessionFile) BranchView() []SessionStoreEntry {
	window, windowed := s.windowView()
	current := s.LeafID
	seen := map[string]bool{}
	out := []SessionStoreEntry{}
	for current != "" && !seen[current] {
		seen[current] = true
		e, ok := s.Entry(current)
		if !ok {
			break
		}
		position := s.byID[current]
		if windowed && position < window.LoadedEntries && len(window.RetainedIDs) > 0 && !window.RetainedIDs[current] {
			break
		}
		out = append(out, e)
		if e.ParentID == nil {
			break
		}
		current = *e.ParentID
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// RestoredSessionSettings is the session context reconstructed from branch rows.
type RestoredSessionSettings struct {
	Messages      []json.RawMessage
	ThinkingLevel string
	ServiceTier   json.RawMessage
	Model         *[2]string
}

// RestoredSettings folds persisted settings over a window seed or the default empty context.
func (s *SessionFile) RestoredSettings() RestoredSessionSettings {
	window, windowed := s.windowView()
	ctx := RestoredSessionSettings{Messages: []json.RawMessage{}, ThinkingLevel: window.ThinkingLevel, ServiceTier: window.ServiceTier, Model: window.Model}
	entries := s.BranchView()
	if windowed {
		start := window.LoadedEntries
		if start < 0 {
			start = 0
		}
		if start > len(s.Entries) {
			start = len(s.Entries)
		}
		entries = s.Entries[start:]
	}
	for _, e := range entries {
		switch e.Type {
		case "model_change":
			provider, model := rawStringValue(e.Fields["provider"]), rawStringValue(e.Fields["modelId"])
			if provider != "" && model != "" {
				pair := [2]string{provider, model}
				ctx.Model = &pair
			}
		case "message":
			raw, ok := entryMessageRaw(e)
			if !ok {
				continue
			}
			if messageRoleValue(raw) == "assistant" {
				m := rawObject(raw)
				provider, model := rawStringValue(m["provider"]), rawStringValue(m["model"])
				if provider != "" && model != "" {
					pair := [2]string{provider, model}
					ctx.Model = &pair
				}
			}
			if !windowed {
				ctx.Messages = append(ctx.Messages, raw)
			}
		case "thinking_level_change":
			if level := rawStringValue(e.Fields["thinkingLevel"]); level != "" {
				ctx.ThinkingLevel = level
			}
		case "service_tier_change":
			ctx.ServiceTier = e.Fields["serviceTier"]
		}
	}
	return ctx
}

// RestoredSettingsFromIndex folds only rows appended after a retained window boundary.
func (s *SessionFile) RestoredSettingsFromIndex() RestoredSessionSettings {
	return s.RestoredSettings()
}

// RestoredSettingsStart reports the first branch position that follows the retained prefix.
func (s *SessionFile) RestoredSettingsStart() int {
	window, ok := s.windowView()
	if !ok {
		return 0
	}
	return window.LoadedEntries
}

// WindowedMessageCount includes the discarded prefix summary and loaded tail.
func (s *SessionFile) WindowedMessageCount() int {
	window, ok := s.windowView()
	if !ok {
		n := 0
		for _, e := range s.Entries {
			if e.Type == "message" {
				n++
			}
		}
		return n
	}
	n := window.MessageCount
	start := window.LoadedEntries
	if start < 0 {
		start = 0
	}
	if start > len(s.Entries) {
		start = len(s.Entries)
	}
	for _, e := range s.Entries[start:] {
		if e.Type == "message" {
			n++
		}
	}
	return n
}

// WindowBoundaryModel returns the model seeded at the retained boundary.
func (s *SessionFile) WindowBoundaryModel() *[2]string {
	window, ok := s.windowView()
	if ok && window.BoundaryModel != nil {
		return window.BoundaryModel
	}
	branch := s.BranchView()
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type != "compaction" {
			continue
		}
		cut := rawStringValue(branch[i].Fields["firstKeptEntryId"])
		for j := i - 1; j >= 0; j-- {
			if cut != "" && branch[j].ID == cut {
				break
			}
			if branch[j].Type == "model_change" {
				provider := rawStringValue(branch[j].Fields["provider"])
				model := rawStringValue(branch[j].Fields["modelId"])
				if provider != "" && model != "" {
					value := [2]string{provider, model}
					return &value
				}
			}
		}
		break
	}
	return nil
}

// SessionMessagesWindowed selects the role-filtered active display transcript without hydrating an unloaded prefix.
func (s *SessionFile) SessionMessagesWindowed(start int64, limit int, keepRole func(string) bool, runningCalls map[string]struct{}) (*SessionMessages, bool) {
	rows := s.displayRows()
	window, windowed := s.windowView()
	prefix := 0
	if windowed {
		for role, count := range window.DisplayRows {
			if keepRole == nil || keepRole(role) {
				prefix += count
			}
		}
	}
	kept := make([]transcriptDisplayRow, 0, len(rows))
	inFlight := -1
	if len(runningCalls) > 0 {
		for i := len(rows) - 1; i >= 0; i-- {
			row := rows[i]
			if messageRoleValue(row.message) != "assistant" {
				continue
			}
			var m map[string]json.RawMessage
			_ = json.Unmarshal(row.message, &m)
			var blocks []map[string]json.RawMessage
			_ = json.Unmarshal(m["content"], &blocks)
			for _, block := range blocks {
				id := rawStringValue(block["id"])
				if rawStringValue(block["type"]) == "toolCall" {
					if _, ok := runningCalls[id]; ok {
						inFlight = i
						break
					}
				}
			}
			if inFlight >= 0 {
				break
			}
		}
	}
	for i, row := range rows {
		role := messageRoleValue(row.message)
		if keepRole != nil && !keepRole(role) {
			continue
		}
		if i == inFlight {
			continue
		}
		kept = append(kept, row)
	}
	total := prefix + len(kept)
	var begin int
	if start < 0 {
		if start == (-1 << 63) {
			begin = 0
		} else {
			back := int(-start)
			if back > total {
				begin = 0
			} else {
				begin = total - back
			}
		}
	} else {
		begin = int(start)
		if begin > total {
			begin = total
		}
	}
	end := begin + limit
	if limit < 0 {
		end = total
	}
	if end < begin || end > total {
		end = total
	}
	if begin < end && begin < prefix {
		return nil, true
	}
	local := begin - prefix
	if local < 0 {
		local = 0
	}
	if local > len(kept) {
		local = len(kept)
	}
	localEnd := end - prefix
	if localEnd < local {
		localEnd = local
	}
	if localEnd > len(kept) {
		localEnd = len(kept)
	}
	result := &SessionMessages{Rows: make([]SessionMessageRow, 0, localEnd-local), Total: total}
	for i := local; i < localEnd; i++ {
		index := prefix + i
		result.Rows = append(result.Rows, SessionMessageRow{Index: index, ID: kept[i].id, Message: kept[i].message})
	}
	return result, false
}

// DurableFirstKeptEntry computes a token-budget cut that never begins at a tool result.
type DurableSessionCut struct {
	FirstKeptEntryID string  `json:"firstKeptEntryId"`
	TurnStartEntryID *string `json:"turnStartEntryId,omitempty"`
	IsSplitTurn      bool    `json:"isSplitTurn"`
}

func (s *SessionFile) DurableFirstKeptEntry(keepRecentTokens uint64) DurableSessionCut {
	entries := s.Entries
	cuts := []int{}
	for i, e := range entries {
		if isSessionCutPoint(e) {
			cuts = append(cuts, i)
		}
	}
	if len(cuts) == 0 {
		if len(entries) == 0 {
			return DurableSessionCut{}
		}
		return DurableSessionCut{FirstKeptEntryID: entries[0].ID}
	}
	cut := cuts[0]
	var accumulated uint64
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Type != "message" {
			continue
		}
		raw, ok := entryMessageRaw(e)
		if !ok {
			continue
		}
		bytes, _ := json.Marshal(raw)
		accumulated += uint64((len(bytes) + 3) / 4)
		if accumulated >= keepRecentTokens {
			cut = cuts[len(cuts)-1]
			for _, candidate := range cuts {
				if candidate >= i {
					cut = candidate
					break
				}
			}
			break
		}
	}
	for cut > 0 && entries[cut-1].Type != "compaction" && entries[cut-1].Type != "message" {
		cut--
	}
	result := DurableSessionCut{FirstKeptEntryID: entries[cut].ID}
	isUser := false
	if entries[cut].Type == "message" {
		isUser = messageRoleValue(entries[cut].Fields["message"]) == "user"
	}
	if !isUser {
		for i := cut; i >= 0; i-- {
			e := entries[i]
			if e.Type == "branch_summary" || e.Type == "custom_message" || e.Type == "message" && (messageRoleValue(e.Fields["message"]) == "user" || messageRoleValue(e.Fields["message"]) == "bashExecution") {
				id := e.ID
				result.TurnStartEntryID = &id
				result.IsSplitTurn = true
				break
			}
		}
	}
	return result
}
func isSessionCutPoint(e SessionStoreEntry) bool {
	switch e.Type {
	case "branch_summary", "custom_message", "compaction":
		return true
	case "message":
		role := messageRoleValue(e.Fields["message"])
		return role != "toolResult" && role != ""
	default:
		return false
	}
}
