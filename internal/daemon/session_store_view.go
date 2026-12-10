package daemon

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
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
func entryMessageRaw(e SessionStoreEntry) (json.RawMessage, bool) {
	if e.Type != "message" {
		return nil, false
	}
	m, ok := e.Fields["message"]
	return m, ok
}

// BranchContains reports whether an ID is on the active parent chain.
func (s *SessionFile) BranchContains(id string) bool {
	if _, exists := s.byID[id]; !exists {
		return false
	}
	window, windowed := s.windowView()
	if window.indexedFloor >= 0 && len(s.chain) == len(s.Entries) {
		position, ok := s.indexedAnchor(id)
		return ok && position >= window.indexedFloor
	}
	for e := range s.reversePageEntries(window, windowed) {
		if e.ID == id {
			return true
		}
	}
	return false
}

// BranchBridged bridges missing parent IDs to the preceding persisted row for accounting.
func (s *SessionFile) BranchBridged() []SessionStoreEntry {
	current := s.ActiveLeafID()
	seen := map[string]bool{}
	out := []SessionStoreEntry{}
	for current != nil && !seen[*current] {
		seen[*current] = true
		e, ok := s.Entry(*current)
		if !ok {
			break
		}
		out = append(out, e)
		if e.ParentID != nil {
			if _, ok := s.Entry(*e.ParentID); ok {
				current = e.ParentID
				continue
			}
			if i, ok := s.byID[e.ID]; ok && i > 0 {
				current = &s.Entries[i-1].ID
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

// SessionName reads the latest session_info name across the entire session.
func (s *SessionFile) SessionName() *string {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		if s.Entries[i].Type == "session_info" {
			name := strings.TrimSpace(rawStringValue(s.Entries[i].Fields["name"]))
			if name != "" {
				return &name
			}
			return nil
		}
	}
	if w, ok := s.windowView(); ok {
		return w.Name
	}
	return nil
}

// SessionState reads the latest lifecycle status on the active branch.
func (s *SessionFile) SessionState() *string {
	window, windowed := s.windowView()
	branch := s.BranchView()
	for i := len(branch) - 1; i >= 0; i-- {
		if windowed && window.State != nil && s.byID[branch[i].ID] < window.LoadedEntries {
			break
		}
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
	if windowed {
		return window.State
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
		if ts := MessageTimestampMS(row.message); ts != nil {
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
	keeping := false
	retained := 0
	for _, e := range branch[:latest] {
		if !keeping && e.ID == cut {
			keeping = true
		}
		if keeping && entryBearsMessage(e) {
			retained++
		}
	}
	out = append(out, compactionSummary(compaction, &retained))
	keeping = false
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
func compactionSummary(e SessionStoreEntry, retained *int) json.RawMessage {
	summary := e.Fields["summary"]
	if len(summary) == 0 {
		summary = json.RawMessage("null")
	}
	tokens := e.Fields["tokensBefore"]
	if len(tokens) == 0 {
		tokens = json.RawMessage("0")
	}
	digest := e.Fields["harnessDigest"]
	var fingerprint json.RawMessage
	if digest != nil {
		fingerprint = e.Fields["harnessStateFingerprint"]
	}
	var ms uint64
	if timestamp, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
		ms = uint64(max(0, timestamp.UnixMilli()))
	}
	b, _ := json.Marshal(struct {
		Role         string          `json:"role"`
		Summary      json.RawMessage `json:"summary"`
		Tokens       json.RawMessage `json:"tokensBefore"`
		Retained     *int            `json:"retainedMessageCount,omitempty"`
		Instructions json.RawMessage `json:"customInstructions,omitempty"`
		Digest       json.RawMessage `json:"harnessDigest,omitempty"`
		Fingerprint  json.RawMessage `json:"harnessStateFingerprint,omitempty"`
		Timestamp    uint64          `json:"timestamp"`
	}{
		Role: "compactionSummary", Summary: summary, Tokens: tokens, Retained: retained,
		Instructions: e.Fields["customInstructions"], Digest: digest, Fingerprint: fingerprint, Timestamp: ms,
	})
	return b
}

// displayRows projects compactions as summary messages at their original positions.
func (s *SessionFile) displayRows() []transcriptDisplayRow {
	rows := []transcriptDisplayRow{}
	for _, e := range s.BranchView() {
		if m, ok := displayMessage(e); ok {
			rows = append(rows, transcriptDisplayRow{e.ID, m})
		}
	}
	return rows
}
func displayMessage(entry SessionStoreEntry) (json.RawMessage, bool) {
	if entry.Type == "compaction" {
		return compactionSummary(entry, nil), true
	}
	return wireMessage(entry)
}

func continuesTranscriptRun(message json.RawMessage) bool {
	role := messageRoleValue(message)
	return role == "toolResult" || role == "custom"
}

// reversePageEntries returns a cursor over retained active ancestry, newest first.
func (s *SessionFile) reversePageEntries(window SessionWindowView, windowed bool) func(func(SessionStoreEntry) bool) {
	current := s.ActiveLeafID()
	seen := map[string]bool{}
	return func(yield func(SessionStoreEntry) bool) {
		for current != nil && !seen[*current] {
			pos, ok := s.byID[*current]
			if !ok || (windowed && pos < window.LoadedEntries && window.RetainedIDs != nil && !window.RetainedIDs[*current]) {
				break
			}
			seen[*current] = true
			entry := s.Entries[pos]
			current = entry.ParentID
			if !yield(entry) {
				return
			}
		}
	}
}

func (s *SessionFile) reverseIndexedEntries(position, floor int) func(func(SessionStoreEntry) bool) {
	return func(yield func(SessionStoreEntry) bool) {
		for position >= floor {
			entry := s.Entries[position]
			parent := s.chain[position].parent
			if parent == position {
				position = -1
			} else {
				position = parent
			}
			if !yield(entry) {
				return
			}
		}
	}
}

// transcriptTail walks backward from the active leaf, projecting only the page and pairing context.
func (s *SessionFile) transcriptTail(limit int, before *string) *TranscriptPageRows {
	window, windowed := s.windowView()
	entries := s.reversePageEntries(window, windowed)
	if before != nil && window.indexedFloor >= 0 && len(s.chain) == len(s.Entries) {
		position, ok := s.indexedAnchor(*before)
		if !ok || position < window.indexedFloor {
			return nil
		}
		entries = s.reverseIndexedEntries(position, window.indexedFloor)
	}
	return collectTranscriptTail(entries, limit, before, len(s.Entries), windowed)
}

func collectTranscriptTail(entries func(func(SessionStoreEntry) bool), limit int, before *string, entryCount int, windowed bool) *TranscriptPageRows {
	var reversed []transcriptDisplayRow
	exclusive := 0
	if before != nil {
		for entry := range entries {
			if entry.ID != *before {
				continue
			}
			if message, ok := displayMessage(entry); ok {
				reversed = append(reversed, transcriptDisplayRow{entry.ID, message})
				exclusive = 1
			}
			break
		}
		if exclusive == 0 {
			return nil
		}
	}
	next := func() (transcriptDisplayRow, bool) {
		for entry := range entries {
			if message, ok := displayMessage(entry); ok {
				return transcriptDisplayRow{entry.ID, message}, true
			}
		}
		return transcriptDisplayRow{}, false
	}
	limit = min(max(limit, 0), entryCount)
	for len(reversed)-exclusive < limit {
		row, ok := next()
		if !ok {
			break
		}
		reversed = append(reversed, row)
	}
	for len(reversed) > 0 && continuesTranscriptRun(reversed[len(reversed)-1].message) {
		row, ok := next()
		if !ok {
			break
		}
		reversed = append(reversed, row)
	}
	selected := len(reversed)
	for range limit {
		row, ok := next()
		if !ok {
			break
		}
		reversed = append(reversed, row)
	}
	_, older := next()
	slices.Reverse(reversed)
	cut := settleTranscriptCut(reversed, len(reversed)-selected)
	return makeTranscriptPage(reversed[cut:len(reversed)-exclusive], older || cut > 0 || windowed)
}

func (s *SessionFile) TranscriptPage(page TranscriptPage) *TranscriptPageRows {
	if page.From != "start" {
		return s.transcriptTail(page.Limit, page.Before)
	}
	window, windowed := s.windowView()
	if window.indexedFloor >= 0 && len(s.chain) == len(s.Entries) {
		return s.indexedForwardPage(page, window.indexedFloor)
	}
	var branch []SessionStoreEntry
	after, until := -1, -1
	for entry := range s.reversePageEntries(window, windowed) {
		if page.After != nil && entry.ID == *page.After {
			if _, ok := displayMessage(entry); !ok {
				return nil
			}
			after = len(branch)
		}
		if page.Until != nil && entry.ID == *page.Until {
			if _, ok := displayMessage(entry); !ok {
				return nil
			}
			until = len(branch)
		}
		branch = append(branch, entry)
	}
	if (page.After != nil && after < 0) || (page.Until != nil && until < 0) {
		return nil
	}
	if after >= 0 && after <= until {
		return makeTranscriptPage(nil, false)
	}
	limit := min(max(page.Limit, 0), len(branch))
	first := len(branch) - 1
	if after >= 0 {
		first = after - 1
	}
	position := first
	next := func() (transcriptDisplayRow, bool) {
		for position >= max(0, until) {
			entry := branch[position]
			position--
			if message, ok := displayMessage(entry); ok {
				return transcriptDisplayRow{entry.ID, message}, true
			}
		}
		return transcriptDisplayRow{}, false
	}
	older := first + 1
	previous := func() (transcriptDisplayRow, bool) {
		for older < len(branch) {
			entry := branch[older]
			older++
			if message, ok := displayMessage(entry); ok {
				return transcriptDisplayRow{entry.ID, message}, true
			}
		}
		return transcriptDisplayRow{}, false
	}
	return collectForwardPage(limit, page.Until, next, previous)
}

func (s *SessionFile) indexedForwardPage(page TranscriptPage, floor int) *TranscriptPageRows {
	resolve := func(id *string, fallback int) (int, bool) {
		if id == nil {
			return fallback, true
		}
		position, ok := s.indexedAnchor(*id)
		if !ok || position < floor {
			return 0, false
		}
		_, display := displayMessage(s.Entries[position])
		return position, display
	}
	leaf := -1
	if position, ok := s.byID[s.LeafID]; s.ActiveLeafID() != nil && ok && position >= floor {
		leaf = position
	}
	last, untilOK := resolve(page.Until, leaf)
	after, afterOK := resolve(page.After, -1)
	if !untilOK || !afterOK {
		return nil
	}
	if last < 0 || (after >= 0 && s.chain[after].depth >= s.chain[last].depth) {
		return makeTranscriptPage(nil, false)
	}
	low := 0
	if after >= 0 {
		low = s.chain[after].depth + 1
	}
	top := s.chain[last].depth
	// Find the first eligible depth without walking the excluded prefix.
	if floor > 0 && after < 0 {
		low = sort.Search(top+1, func(depth int) bool { return s.ancestorAt(last, depth) >= floor })
	}
	// Seek to the end of each chunk, then collect its positions in forward order.
	var chunk [64]int
	cursor, end := 0, 0
	next := func() (transcriptDisplayRow, bool) {
		for {
			if cursor == end {
				if low > top {
					return transcriptDisplayRow{}, false
				}
				end = min(len(chunk), top-low+1)
				position := s.ancestorAt(last, low+end-1)
				for i := end - 1; i >= 0; i-- {
					chunk[i] = position
					position = s.chain[position].parent
				}
				cursor = 0
				low += end
			}
			entry := s.Entries[chunk[cursor]]
			cursor++
			if message, ok := displayMessage(entry); ok {
				return transcriptDisplayRow{entry.ID, message}, true
			}
		}
	}
	previous := func() (transcriptDisplayRow, bool) {
		for after >= floor {
			position := after
			after = s.chain[position].parent
			if after == position {
				after = -1
			}
			entry := s.Entries[position]
			if message, ok := displayMessage(entry); ok {
				return transcriptDisplayRow{entry.ID, message}, true
			}
		}
		return transcriptDisplayRow{}, false
	}
	return collectForwardPage(min(max(page.Limit, 0), len(s.Entries)), page.Until, next, previous)
}

func collectForwardPage(limit int, until *string, next, previous func() (transcriptDisplayRow, bool)) *TranscriptPageRows {
	var rows []transcriptDisplayRow
	// Project the page, a probe, and at most one page of pairing context.
	for _, count := range []int{limit, limit, 1} {
		for range count {
			row, ok := next()
			if !ok {
				break
			}
			rows = append(rows, row)
		}
	}
	available := len(rows)
	if until != nil && available > 0 && rows[available-1].id == *until {
		available--
	}
	if available <= limit {
		return makeTranscriptPage(rows[:available], false)
	}
	if limit == 0 {
		return makeTranscriptPage(nil, true)
	}
	var context []transcriptDisplayRow
	for range limit {
		row, ok := previous()
		if !ok {
			break
		}
		context = append(context, row)
	}
	slices.Reverse(context)
	pageStart := len(context)
	cut := settleTranscriptCut(append(context, rows...), pageStart+limit)
	if cut > pageStart {
		return makeTranscriptPage(rows[:cut-pageStart], true)
	}
	// If the first cut splits a run, return the remainder up to the exclusive anchor.
	rows = rows[:available]
	for row, ok := next(); ok && (until == nil || row.id != *until); row, ok = next() {
		rows = append(rows, row)
	}
	return makeTranscriptPage(rows, false)
}

func makeTranscriptPage(selected []transcriptDisplayRow, more bool) *TranscriptPageRows {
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
				if id, ok := rawJSONString(b["id"]); ok && rawStringValue(b["type"]) == "toolCall" {
					pending[id] = append(pending[id], i)
				}
			}
		case "toolResult":
			id, ok := rawJSONString(m["toolCallId"])
			if !ok {
				continue
			}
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
		if _, exists := s.byID[""]; s.leafCleared || !exists {
			return nil
		}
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
func (s *SessionFile) RecordAnthropicWarningShown() {
	anthropicWarningViews.Store(s, true)
	if old := s.published.Load(); old != nil {
		snap := *old
		snap.AnthropicWarning = true
		s.published.Store(&snap)
	}
}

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
			m = compactionSummary(e, nil)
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
	rows := make([]SessionMessageRow, len(m.Rows))
	for i, row := range m.Rows {
		row.Message = elideSnapshotImagePayload(row.Message)
		rows[i] = row
	}
	return json.Marshal(struct {
		Messages []SessionMessageRow `json:"messages"`
		Total    int                 `json:"total"`
	}{rows, m.Total})
}

// CompileRoleFilter builds an OR matcher for glob role patterns.
func CompileRoleFilter(patterns []string) (func(string) bool, error) {
	matchers := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		body, err := types.GlobRegexp(pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid role glob %q: %w", pattern, err)
		}
		matcher, err := regexp.Compile("^" + body + "$")
		if err != nil {
			return nil, fmt.Errorf("invalid role glob %q: %w", pattern, err)
		}
		matchers = append(matchers, matcher)
	}
	return func(role string) bool {
		for _, matcher := range matchers {
			if matcher.MatchString(role) {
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
			counts["compactionSummary"]++
		} else if m, ok = wireMessage(e); ok {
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
			var ms *uint64
			if json.Unmarshal(e.Fields["activeMsSinceCompaction"], &ms) != nil || ms == nil {
				continue
			}
			var epoch *string
			if json.Unmarshal(e.Fields["compactionEpoch"], &epoch) != nil {
				epoch = nil
			}
			return *ms, epoch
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
		if ts := MessageTimestampMS(raw); ts != nil {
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
	indexedFloor          int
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
func (s *SessionFile) SetWindowView(window SessionWindowView) {
	s.detachedWindow = nil
	window.RetainedIDs = maps.Clone(window.RetainedIDs)
	window.indexedFloor = 0
	if window.RetainedIDs != nil && window.LoadedEntries > len(s.Entries) {
		window.indexedFloor = -1
	} else if window.RetainedIDs != nil {
		// Indexed jumps are safe only when every excluded entry precedes every retained entry.
		for i, entry := range s.Entries[:min(max(window.LoadedEntries, 0), len(s.Entries))] {
			if window.RetainedIDs[entry.ID] {
				continue
			}
			if i != window.indexedFloor {
				window.indexedFloor = -1
				break
			}
			window.indexedFloor++
		}
	}
	sessionWindowViews.Store(s, window)
	s.publishStoreState()
}

// ClearWindowView removes window metadata after the store is fully hydrated.
func (s *SessionFile) ClearWindowView() {
	s.detachedWindow = nil
	sessionWindowViews.Delete(s)
	anthropicWarningViews.Delete(s)
	s.publishStoreState()
}
func (s *SessionFile) windowView() (SessionWindowView, bool) {
	if s.detachedWindow != nil {
		return *s.detachedWindow, true
	}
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
	out := []SessionStoreEntry{}
	for entry := range s.reversePageEntries(window, windowed) {
		out = append(out, entry)
	}
	slices.Reverse(out)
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
	window, windowed := s.windowView()
	prefix := 0
	if windowed {
		for role, count := range window.DisplayRows {
			if keepRole == nil || keepRole(role) {
				prefix += count
			}
		}
	}
	var kept []SessionStoreEntry
	checkRunning := len(runningCalls) > 0
	entries := s.reversePageEntries(window, windowed)
	if position, ok := s.byID[s.LeafID]; s.ActiveLeafID() != nil && ok && window.indexedFloor >= 0 && len(s.chain) == len(s.Entries) {
		entries = s.reverseIndexedEntries(position, window.indexedFloor)
	}
	for entry := range entries {
		var role string
		switch entry.Type {
		case "compaction":
			role = "compactionSummary"
		case "custom_message":
			valid := true
			for key, value := range entry.Fields {
				if key != "role" && key != "timestamp" && len(value) > 0 && !json.Valid(value) {
					valid = false
					break
				}
			}
			if !valid {
				continue
			}
			role = "custom"
		case "message":
			raw, ok := entryMessageRaw(entry)
			if !ok {
				continue
			}
			var roleOnly struct {
				Role *string `json:"role"`
			}
			if json.Unmarshal(raw, &roleOnly) != nil || roleOnly.Role == nil {
				continue
			}
			role = *roleOnly.Role
			if checkRunning && role == "assistant" {
				// Only the newest assistant can represent work still in flight.
				checkRunning = false
				var blocks []map[string]json.RawMessage
				_ = json.Unmarshal(rawObject(raw)["content"], &blocks)
				for _, block := range blocks {
					if _, ok := runningCalls[rawStringValue(block["id"])]; ok && rawStringValue(block["type"]) == "toolCall" {
						role = ""
						break
					}
				}
				if role == "" {
					continue
				}
			}
		default:
			continue
		}
		if keepRole == nil || keepRole(role) {
			kept = append(kept, entry)
		}
	}
	total := prefix + len(kept)
	begin := int(min(start, int64(total)))
	if start < 0 {
		begin = int(max(0, int64(total)+start))
	}
	end := total
	if limit >= 0 {
		end = begin + min(limit, total-begin)
	}
	if begin < end && begin < prefix {
		return nil, true
	}
	result := &SessionMessages{Rows: make([]SessionMessageRow, 0, end-begin), Total: total}
	for index := begin; index < end; index++ {
		entry := kept[total-1-index]
		message, _ := displayMessage(entry)
		result.Rows = append(result.Rows, SessionMessageRow{Index: index, ID: entry.ID, Message: message})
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
	branch := s.BranchView()
	entries := make([]types.FileEntry, 0, len(branch))
	for _, entry := range branch {
		if row, ok := EntryAsFileEntry(entry); ok {
			entries = append(entries, row)
		}
	}
	if len(entries) == 0 {
		return DurableSessionCut{}
	}
	cut := core.FindCutPoint(entries, 0, len(entries), keepRecentTokens)
	result := DurableSessionCut{FirstKeptEntryID: entries[cut.FirstKeptEntryIndex].ID, IsSplitTurn: cut.IsSplitTurn}
	if cut.TurnStartIndex != nil {
		result.TurnStartEntryID = entries[*cut.TurnStartIndex].EntryID()
	}
	return result
}
