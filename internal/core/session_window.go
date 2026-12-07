package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

const windowChunkBytes = 64 * 1024

type reverseLines struct {
	file      *os.File
	position  uint64
	pending   []byte
	reads     WindowReadStats
	lineStart uint64
}

func (r *reverseLines) next() ([]byte, bool, error) {
	for {
		if index := bytes.LastIndexByte(r.pending, '\n'); index >= 0 {
			line := append([]byte(nil), r.pending[index+1:]...)
			r.pending = r.pending[:index]
			r.lineStart = r.position + uint64(len(r.pending)) + 1
			if len(line) > 0 {
				return line, true, nil
			}
			continue
		}
		if r.position == 0 {
			line := append([]byte(nil), r.pending...)
			r.pending = nil
			r.lineStart = 0
			if len(line) == 0 {
				return nil, false, nil
			}
			return line, true, nil
		}
		count := uint64(windowChunkBytes)
		if r.position < count {
			count = r.position
		}
		r.position -= count
		chunk := make([]byte, count)
		if _, err := r.file.ReadAt(chunk, int64(r.position)); err != nil {
			return nil, false, err
		}
		r.reads.JSONLBytes += count
		r.reads.JSONLRanges = append(r.reads.JSONLRanges, [2]uint64{r.position, count})
		r.pending = append(chunk, r.pending...)
	}
}

type windowContent struct {
	Type string `json:"type"`
}
type windowMessageMeta struct {
	Role      json.RawMessage `json:"role"`
	Usage     json.RawMessage `json:"usage"`
	Content   json.RawMessage `json:"content"`
	Timestamp json.RawMessage `json:"timestamp"`
}

func (m *windowMessageMeta) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*m = windowMessageMeta{Role: fields["role"], Usage: fields["usage"], Content: fields["content"], Timestamp: fields["timestamp"]}
	return nil
}

type windowEnvelope struct {
	Type       string             `json:"type"`
	ID         *string            `json:"id"`
	ParentID   *string            `json:"parentId"`
	Message    *windowMessageMeta `json:"message"`
	CustomType *string            `json:"customType"`
	Timestamp  json.RawMessage    `json:"timestamp"`
}

func (e *windowEnvelope) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*e = windowEnvelope{}
	for _, field := range []struct {
		name string
		dest any
	}{
		{"type", &e.Type},
		{"id", &e.ID},
		{"parentId", &e.ParentID},
		{"message", &e.Message},
		{"customType", &e.CustomType},
		{"timestamp", &e.Timestamp},
	} {
		if raw, ok := fields[field.name]; ok {
			if err := json.Unmarshal(raw, field.dest); err != nil {
				return err
			}
		}
	}
	return nil
}

type olderPathUsage struct {
	input, output, cacheRead, cacheWrite uint64
	cost                                 float64
}
type olderUsageRecord struct {
	id    string
	usage olderPathUsage
}
type backwardWalk struct {
	retained              []types.FileEntry
	rawEntries            []string
	metadataEntries       []string
	messageCount          uint64
	olderPathStats        WindowStats
	olderUsage            []olderUsageRecord
	olderAggregates       map[string]olderPathUsage
	firstUserLine         []byte
	expected              *string
	leafID                *string
	firstKept             *string
	foundBoundary         bool
	retainedStart         uint64
	CompactionCount       uint64
	nonBootstrap          bool
	goal                  *types.GoalState
	AnthropicWarningShown bool
	windowDone            bool
	seen                  map[string]bool
	thinking              *string
	tierSeen              bool
	tier                  *types.ServiceTier
	model                 *[2]string
	boundaryModel         *[2]string
	header                *types.FileEntry
}

func displayRole(entryType string, messageRole *string) *string {
	var role string
	switch entryType {
	case "message":
		if messageRole == nil {
			return nil
		}
		role = *messageRole
	case "custom_message":
		role = "custom"
	case "compaction":
		role = "compactionSummary"
	default:
		return nil
	}
	return &role
}
func DisplayRole(entryType string, messageRole *string) *string {
	return displayRole(entryType, messageRole)
}
func usageFromRaw(raw json.RawMessage) olderPathUsage {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	var value olderPathUsage
	_ = json.Unmarshal(fields["input"], &value.input)
	_ = json.Unmarshal(fields["output"], &value.output)
	_ = json.Unmarshal(fields["cacheRead"], &value.cacheRead)
	_ = json.Unmarshal(fields["cacheWrite"], &value.cacheWrite)
	var cost map[string]json.RawMessage
	_ = json.Unmarshal(fields["cost"], &cost)
	_ = json.Unmarshal(cost["total"], &value.cost)
	return value
}
func (w *backwardWalk) noteRow(meta windowEnvelope, line []byte, text string) {
	if meta.Type != "model_change" && meta.Type != "thinking_level_change" && meta.Type != "service_tier_change" {
		w.nonBootstrap = true
	}
	if meta.Type == "compaction" {
		w.CompactionCount++
	}
	if meta.Type == "message" {
		w.messageCount++
		if meta.Message != nil {
			var role string
			if json.Unmarshal(meta.Message.Role, &role) == nil && role == "user" {
				w.firstUserLine = append(w.firstUserLine[:0], line...)
			}
		}
	}
	if w.windowDone && (meta.Type == "session_info" || meta.Type == "session_state" || meta.Type == "agent_status" || meta.Type == "git_state" || meta.Type == "child_usage_attributed" || (meta.Type == "custom" && meta.CustomType != nil && (*meta.CustomType == "provider_quota_park" || *meta.CustomType == "provider_quota_resume"))) {
		w.metadataEntries = append(w.metadataEntries, text)
	}
	if meta.Type == "child_usage_attributed" {
		var row struct {
			Target    string          `json:"targetId"`
			Aggregate json.RawMessage `json:"aggregateUsage"`
		}
		if json.Unmarshal([]byte(text), &row) == nil && len(row.Aggregate) > 0 && row.Aggregate[0] == '{' {
			if _, ok := w.olderAggregates[row.Target]; !ok {
				w.olderAggregates[row.Target] = usageFromRaw(row.Aggregate)
			}
		}
	}
}
func (w *backwardWalk) recordOlderPath(meta windowEnvelope, id, text string) bool {
	var messageRole *string
	if meta.Message != nil {
		if err := json.Unmarshal(meta.Message.Role, &messageRole); err != nil {
			messageRole = nil
		}
	}
	if role := displayRole(meta.Type, messageRole); role != nil && w.windowDone {
		if w.olderPathStats.DisplayRows == nil {
			w.olderPathStats.DisplayRows = make(map[string]uint64)
		}
		w.olderPathStats.DisplayRows[*role]++
	}
	if w.windowDone && meta.Type == "message" && meta.Message != nil {
		w.olderPathStats.TotalMessages++
		var role string
		if messageRole != nil {
			role = *messageRole
		}
		switch role {
		case "user":
			w.olderPathStats.UserMessages++
		case "toolResult":
			w.olderPathStats.ToolResults++
		case "assistant":
			w.olderPathStats.AssistantMessages++
			var blocks []windowContent
			if json.Unmarshal(meta.Message.Content, &blocks) == nil {
				for _, block := range blocks {
					if block.Type == "toolCall" {
						w.olderPathStats.ToolCalls++
					}
				}
			}
			w.olderUsage = append(w.olderUsage, olderUsageRecord{id, usageFromRaw(meta.Message.Usage)})
		}
	} else if w.windowDone {
		if row := BilledLine(meta.Type, text); row != nil {
			u := olderPathUsage{input: row.Usage.Input, output: row.Usage.Output, cacheRead: row.Usage.CacheRead, cacheWrite: row.Usage.CacheWrite, cost: float64(row.Usage.Cost.Total)}
			w.olderUsage = append(w.olderUsage, olderUsageRecord{id, u})
		}
	}
	w.expected = meta.ParentID
	if meta.Type == "message" && meta.Message != nil && messageRole != nil && *messageRole == "assistant" && w.model == nil {
		var entry types.FileEntry
		if json.Unmarshal([]byte(text), &entry) != nil {
			return false
		}
		if !entry.Unknown {
			var message map[string]json.RawMessage
			var provider, model string
			if json.Unmarshal(entry.Fields.Values["message"], &message) != nil ||
				json.Unmarshal(message["provider"], &provider) != nil || json.Unmarshal(message["model"], &model) != nil {
				return false
			}
			w.model = &[2]string{provider, model}
		}
	}
	return true
}
func (w *backwardWalk) absorbPathEntry(entry *types.FileEntry) {
	if entry == nil || entry.Unknown {
		return
	}
	fields := entry.Fields.Values
	if w.goal == nil && entry.Type == "custom" && windowRawString(fields, "customType") == GoalStateCustomType {
		var data any
		if json.Unmarshal(fields["data"], &data) == nil && IsPersistedGoalState(data) {
			var goal types.GoalState
			if json.Unmarshal(fields["data"], &goal) == nil {
				goal = NormalizeGoalState(goal)
				w.goal = &goal
			}
		}
	}
	if !w.AnthropicWarningShown && entry.Type == "custom" && windowRawString(fields, "customType") == "anthropic_subscription_warning_shown" {
		var data struct {
			Shown bool `json:"shown"`
		}
		_ = json.Unmarshal(fields["data"], &data)
		w.AnthropicWarningShown = data.Shown
	}
	switch entry.Type {
	case "thinking_level_change":
		v := windowRawString(fields, "thinkingLevel")
		if w.thinking == nil {
			w.thinking = &v
		}
	case "service_tier_change":
		if !w.tierSeen {
			w.tierSeen = true
			var tier *types.ServiceTier
			_ = json.Unmarshal(fields["serviceTier"], &tier)
			w.tier = tier
		}
	case "model_change":
		v := [2]string{windowRawString(fields, "provider"), windowRawString(fields, "modelId")}
		if w.model == nil {
			w.model = &v
		}
		if w.windowDone && w.boundaryModel == nil {
			w.boundaryModel = &v
		}
	case "compaction":
		var first string
		_ = json.Unmarshal(fields["firstKeptEntryId"], &first)
		if w.firstKept == nil {
			w.firstKept = &first
			if first == "" {
				w.foundBoundary = true
			}
		}
	}
}
func (w *backwardWalk) visit(line []byte, reader *reverseLines) (bool, bool, error) {
	var meta windowEnvelope
	if !utf8.Valid(line) || json.Unmarshal(line, &meta) != nil || meta.Type == "" {
		return false, false, nil
	}
	if bytes.Equal(bytes.TrimSpace(meta.Timestamp), []byte("null")) ||
		(meta.Type == "message" && meta.Message != nil && bytes.Equal(bytes.TrimSpace(meta.Message.Timestamp), []byte("null"))) {
		return false, false, nil
	}
	if meta.Type == "session" {
		if reader.position != 0 || len(bytes.TrimSpace(reader.pending)) > 0 {
			return false, false, nil
		}
		var entry types.FileEntry
		if json.Unmarshal(line, &entry) != nil || entry.Unknown {
			return false, false, nil
		}
		w.header = &entry
		return true, true, nil
	}
	w.noteRow(meta, line, string(line))
	if meta.ID == nil {
		return false, false, nil
	}
	id := *meta.ID
	if w.seen[id] {
		return false, false, nil
	}
	w.seen[id] = true
	if w.leafID == nil {
		leaf := id
		w.leafID = &leaf
		w.expected = &leaf
	}
	onPath := w.expected != nil && *w.expected == id
	if onPath && !w.recordOlderPath(meta, id, string(line)) {
		return false, false, nil
	}
	needEntry := !w.windowDone || (onPath && (meta.Type == "model_change" || meta.Type == "thinking_level_change" || meta.Type == "service_tier_change" || (w.goal == nil && meta.CustomType != nil && *meta.CustomType == GoalStateCustomType) || (!w.AnthropicWarningShown && meta.CustomType != nil && *meta.CustomType == "anthropic_subscription_warning_shown")))
	var entry *types.FileEntry
	if needEntry {
		var parsed types.FileEntry
		if json.Unmarshal(line, &parsed) != nil {
			return false, false, nil
		}
		entry = &parsed
	}
	if onPath {
		w.absorbPathEntry(entry)
		if w.firstKept != nil && *w.firstKept == id {
			w.foundBoundary = true
		}
	}
	if !w.windowDone {
		w.retainedStart = reader.lineStart
		w.retained = append(w.retained, *entry)
		w.rawEntries = append(w.rawEntries, string(line))
		w.windowDone = w.foundBoundary
	}
	return true, false, nil
}
func (w *backwardWalk) finalizeRows() {
	reverseEntries(w.retained)
	reverseStrings(w.rawEntries)
	reverseStrings(w.metadataEntries)
	retainedIDs := map[string]bool{}
	for _, entry := range w.retained {
		if id := entry.EntryID(); id != nil {
			retainedIDs[*id] = true
		}
	}
	latest := map[string]int{}
	keep := map[int]bool{}
	for index, row := range w.metadataEntries {
		var data map[string]json.RawMessage
		if json.Unmarshal([]byte(row), &data) != nil {
			continue
		}
		var kind string
		_ = json.Unmarshal(data["type"], &kind)
		switch kind {
		case "session_info", "session_state", "git_state":
			latest[kind] = index
		case "child_usage_attributed":
			var target string
			if raw, ok := data["targetId"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && json.Unmarshal(raw, &target) == nil && retainedIDs[target] {
				latest["attribution:"+target] = index
			}
		case "custom":
			customType := windowRawString(data, "customType")
			if customType == "provider_quota_park" || customType == "provider_quota_resume" {
				keep[index] = true
			}
		}
	}
	for _, index := range latest {
		keep[index] = true
	}
	filtered := make([]string, 0, len(keep))
	for i, row := range w.metadataEntries {
		if keep[i] {
			filtered = append(filtered, row)
		}
	}
	w.metadataEntries = filtered
}
func (w *backwardWalk) foldOlderUsage() {
	for i := len(w.olderUsage) - 1; i >= 0; i-- {
		record := w.olderUsage[i]
		u, ok := w.olderAggregates[record.id]
		if !ok {
			u = record.usage
		}
		w.olderPathStats.Input += u.input
		w.olderPathStats.Output += u.output
		w.olderPathStats.CacheRead += u.cacheRead
		w.olderPathStats.CacheWrite += u.cacheWrite
		w.olderPathStats.Cost += u.cost
	}
}
func reverseEntries(rows []types.FileEntry) {
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
}
func reverseStrings(rows []string) {
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
}
func windowRawString(fields map[string]json.RawMessage, key string) string {
	var v string
	_ = json.Unmarshal(fields[key], &v)
	return v
}

type WindowedSessionStore struct {
	path              string
	entries           []types.FileEntry
	rawEntries        []string
	metadataEntries   []string
	messageCount      uint64
	olderPathStats    WindowStats
	firstUserMessage  json.RawMessage
	leafID            string
	settings          SessionContext
	boundaryModel     *[2]string
	full              bool
	retainedWholeFile bool
	snapshot          windowSnapshot
	reads             WindowReadStats
	detached          bool
}

// OpenWindow opens the active compacted window without hydrating discarded message bodies.
func OpenWindow(path string) (*WindowedSessionStore, error) { return openWindow(path) }
func openWindow(path string) (*WindowedSessionStore, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	generation := generationFromInfo(info)
	size := uint64(info.Size())
	reads := WindowReadStats{}
	if snapshot := loadWindowSnapshot(path, file, &reads); snapshot != nil {
		if store, err := windowFromSnapshot(path, file, *snapshot, reads); err != nil {
			return nil, err
		} else if store != nil {
			return store, nil
		}
	}
	if size == 0 {
		return nil, nil
	}
	var last [1]byte
	if _, err = file.ReadAt(last[:], int64(size-1)); err != nil {
		return nil, err
	}
	if last[0] != '\n' {
		return nil, nil
	}
	reads.JSONLBytes++
	reads.JSONLRanges = append(reads.JSONLRanges, [2]uint64{size - 1, 1})
	reader := reverseLines{file: file, position: size, lineStart: 0, reads: reads}
	walk := backwardWalk{olderAggregates: make(map[string]olderPathUsage), seen: make(map[string]bool)}
	for {
		line, ok, err := reader.next()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		valid, header, err := walk.visit(line, &reader)
		if err != nil {
			return nil, err
		}
		if !valid {
			return nil, nil
		}
		if header {
			break
		}
	}
	var headerVersion uint32
	if walk.header != nil {
		_ = json.Unmarshal(walk.header.Fields.Values["version"], &headerVersion)
	}
	if walk.header == nil || headerVersion != 3 || walk.expected != nil || walk.leafID == nil {
		return nil, nil
	}
	header := *walk.header
	walk.retained = append(walk.retained, header)
	walk.finalizeRows()
	walk.foldOlderUsage()
	if len(walk.retained) == 0 {
		return nil, nil
	}
	var firstUser json.RawMessage
	if len(walk.firstUserLine) > 0 {
		var row map[string]json.RawMessage
		if json.Unmarshal(walk.firstUserLine, &row) == nil {
			firstUser = append(json.RawMessage(nil), row["message"]...)
		}
	}
	thinking := "off"
	thinkingPresent := walk.thinking != nil
	if thinkingPresent {
		thinking = *walk.thinking
	}
	var tier *types.ServiceTier
	if walk.tierSeen {
		tier = walk.tier
	}
	headerJSON := serializeSessionEntry(walk.retained[0])
	snapshot := windowSnapshot{Version: windowSnapshotVersion, Generation: generation, Header: headerJSON, Start: walk.retainedStart, Leaf: *walk.leafID, Thinking: thinking, ThinkingPresent: thinkingPresent, Tier: tier, TierPresent: walk.tierSeen, Model: walk.model, BoundaryModel: walk.boundaryModel, Metadata: append([]string(nil), walk.metadataEntries...), MessageCount: walk.messageCount, CompactionCount: walk.CompactionCount, Stats: walk.olderPathStats, FirstUser: firstUser, Goal: walk.goal, AnthropicWarningShown: walk.AnthropicWarningShown, NonBootstrap: walk.nonBootstrap, RetainedWholeFile: !walk.windowDone}
	if !validGeneration(generation, file, path) {
		return nil, nil
	}
	_ = saveWindowSnapshot(path, snapshot)
	applyWindowAttributions(walk.retained, walk.metadataEntries)
	applyChildUsageAttributions(walk.retained)
	store := &WindowedSessionStore{path: path, entries: walk.retained, rawEntries: walk.rawEntries, metadataEntries: walk.metadataEntries, messageCount: walk.messageCount, olderPathStats: walk.olderPathStats, firstUserMessage: firstUser, leafID: *walk.leafID, settings: SessionContext{ThinkingLevel: thinking, ServiceTier: tier, Model: walk.model}, boundaryModel: walk.boundaryModel, full: false, retainedWholeFile: !walk.windowDone, snapshot: snapshot, reads: reader.reads}
	return store, nil
}
func windowFromSnapshot(path string, file *os.File, snapshot windowSnapshot, reads WindowReadStats) (*WindowedSessionStore, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	header, err := bufio.NewReader(file).ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	reads.JSONLBytes += uint64(len(header))
	reads.JSONLRanges = append(reads.JSONLRanges, [2]uint64{0, uint64(len(header))})
	var canonical types.FileEntry
	if json.Unmarshal(bytes.TrimSuffix(header, []byte{'\n'}), &canonical) != nil || canonical.Unknown || serializeSessionEntry(canonical) != snapshot.Header || snapshot.Start < uint64(len(header)) {
		return nil, nil
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if snapshot.Start > uint64(info.Size()) {
		return nil, nil
	}
	if _, err = file.Seek(int64(snapshot.Start), io.SeekStart); err != nil {
		return nil, err
	}
	var rawEntries []string
	var entries []types.FileEntry
	seen := make(map[string]bool)
	reader := bufio.NewReader(file)
	var readBytes uint64
	for {
		line, e := reader.ReadBytes('\n')
		readBytes += uint64(len(line))
		if len(line) == 0 && e != nil {
			if e == io.EOF {
				break
			}
			return nil, e
		}
		trim := bytes.TrimSuffix(line, []byte{'\n'})
		if len(trim) > 0 {
			var entry types.FileEntry
			if !utf8.Valid(trim) || json.Unmarshal(trim, &entry) != nil || seen[entry.ID] {
				return nil, nil
			}
			seen[entry.ID] = true
			entries = append(entries, entry)
			rawEntries = append(rawEntries, string(trim))
		}
		if e != nil {
			if e == io.EOF {
				break
			}
			return nil, e
		}
	}
	reads.JSONLBytes += readBytes
	reads.JSONLRanges = append(reads.JSONLRanges, [2]uint64{snapshot.Start, readBytes})
	if len(entries) == 0 {
		return nil, nil
	}
	leafID := entries[len(entries)-1].EntryID()
	if leafID == nil || *leafID != snapshot.Leaf || !validGeneration(snapshot.Generation, file, path) {
		return nil, nil
	}
	entries = append([]types.FileEntry{canonical}, entries...)
	applyWindowAttributions(entries, snapshot.Metadata)
	applyChildUsageAttributions(entries)
	reads.CacheHit = true
	return &WindowedSessionStore{path: path, entries: entries, rawEntries: rawEntries, metadataEntries: append([]string(nil), snapshot.Metadata...), messageCount: snapshot.MessageCount, olderPathStats: snapshot.Stats, firstUserMessage: append(json.RawMessage(nil), snapshot.FirstUser...), leafID: snapshot.Leaf, settings: SessionContext{ThinkingLevel: snapshot.Thinking, ServiceTier: snapshot.Tier, Model: snapshot.Model}, boundaryModel: snapshot.BoundaryModel, full: false, retainedWholeFile: snapshot.RetainedWholeFile, snapshot: snapshot, reads: reads}, nil
}
func applyWindowAttributions(entries []types.FileEntry, metadata []string) {
	for _, line := range metadata {
		var row map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &row) != nil {
			continue
		}
		if windowRawString(row, "type") != "child_usage_attributed" {
			continue
		}
		target := windowRawString(row, "targetId")
		usage := row["aggregateUsage"]
		for i := range entries {
			if entries[i].ID == target && entries[i].Type == "message" && entryRole(entries[i]) == "assistant" {
				var message types.OrderedObject
				if json.Unmarshal(entries[i].Fields.Values["message"], &message) == nil {
					message.Set("usage", usage)
					entries[i].Fields.Set("message", mustMarshalObject(message))
				}
				break
			}
		}
	}
}
func mustMarshalObject(v any) json.RawMessage { data, _ := json.Marshal(v); return data }
func (w *WindowedSessionStore) TakeRawEntries() []string {
	v := w.rawEntries
	w.rawEntries = nil
	return v
}
func (w *WindowedSessionStore) TakeMetadataEntries() []string {
	v := w.metadataEntries
	w.metadataEntries = nil
	return v
}
func (w *WindowedSessionStore) TakeRetained() ([]types.FileEntry, []string) {
	w.detached = true
	entries, raw := w.entries, w.rawEntries
	w.entries = nil
	w.rawEntries = nil
	return entries, raw
}
func (w *WindowedSessionStore) AppendEntry(entry types.FileEntry) {
	if !w.detached && entry.Type == "child_usage_attributed" {
		target := windowRawString(entry.Fields.Values, "targetId")
		usage := entry.Fields.Values["aggregateUsage"]
		for i := len(w.entries) - 1; i >= 0; i-- {
			if w.entries[i].ID == target && w.entries[i].Type == "message" && entryRole(w.entries[i]) == "assistant" {
				var msg types.OrderedObject
				if json.Unmarshal(w.entries[i].Fields.Values["message"], &msg) == nil {
					msg.Set("usage", usage)
					w.entries[i].Fields.Set("message", mustMarshalObject(msg))
				}
				break
			}
		}
	}
	updateWindowSnapshot(&w.snapshot, entry)
	if entry.Type == "message" {
		w.messageCount++
	}
	if len(w.firstUserMessage) == 0 && entry.Type == "message" && entryRole(entry) == "user" {
		w.firstUserMessage = append(json.RawMessage(nil), entry.Fields.Values["message"]...)
	}
	w.settings.ThinkingLevel = w.snapshot.Thinking
	w.settings.ServiceTier = w.snapshot.Tier
	w.settings.Model = w.snapshot.Model
	if id := entry.EntryID(); id != nil {
		w.leafID = *id
	}
	if !w.detached {
		w.entries = append(w.entries, entry)
	}
}
func (w *WindowedSessionStore) Entries() []types.FileEntry        { return w.entries }
func (w *WindowedSessionStore) RetainedDetached() bool            { return w.detached }
func (w *WindowedSessionStore) FullHistory() bool                 { return w.full }
func (w *WindowedSessionStore) RetainedWholeFile() bool           { return w.retainedWholeFile }
func (w *WindowedSessionStore) Settings() *SessionContext         { return &w.settings }
func (w *WindowedSessionStore) HasNonBootstrapEntries() bool      { return w.snapshot.NonBootstrap }
func (w *WindowedSessionStore) ReadStats() *WindowReadStats       { return &w.reads }
func (w *WindowedSessionStore) CompactionCount() uint64           { return w.snapshot.CompactionCount }
func (w *WindowedSessionStore) GoalState() *types.GoalState       { return w.snapshot.Goal }
func (w *WindowedSessionStore) AnthropicWarningShown() bool       { return w.snapshot.AnthropicWarningShown }
func (w *WindowedSessionStore) HasThinkingLevel() bool            { return w.snapshot.ThinkingPresent }
func (w *WindowedSessionStore) HasServiceTier() bool              { return w.snapshot.TierPresent }
func (w *WindowedSessionStore) RawEntries() []string              { return w.rawEntries }
func (w *WindowedSessionStore) MetadataEntries() []string         { return w.metadataEntries }
func (w *WindowedSessionStore) OlderPathStats() *WindowStats      { return &w.olderPathStats }
func (w *WindowedSessionStore) MessageCount() uint64              { return w.messageCount }
func (w *WindowedSessionStore) FirstUserMessage() json.RawMessage { return w.firstUserMessage }
func (w *WindowedSessionStore) LeafID() string                    { return w.leafID }
func (w *WindowedSessionStore) SourcePath() string                { return w.path }
func (w *WindowedSessionStore) BoundaryModel() *[2]string         { return w.boundaryModel }
func (w *WindowedSessionStore) Context() SessionContext {
	if w.detached {
		panic("a detached window's transcript context comes from the owning manager")
	}
	context := buildSessionContext(w.entries, &w.leafID)
	if !w.full {
		context.ThinkingLevel = w.settings.ThinkingLevel
		context.ServiceTier = w.settings.ServiceTier
		context.Model = w.settings.Model
	}
	return context
}
func (w *WindowedSessionStore) EnsureFullHistory() error {
	if w.full {
		return nil
	}
	data, err := os.ReadFile(w.path)
	if err != nil {
		return err
	}
	entries, err := parseSessionJSONL(data)
	if err != nil {
		return err
	}
	w.entries = entries
	w.full = true
	w.detached = false
	return nil
}
func parseSessionJSONL(data []byte) ([]types.FileEntry, error) {
	return parseSessionEntries(string(data)), nil
}
