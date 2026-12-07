package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

// Version 12 invalidates summaries that may have counted rows with null timestamps.
const windowSnapshotVersion = 15

type generation struct {
	Length  uint64 `json:"len"`
	Device  uint64 `json:"dev"`
	Inode   uint64 `json:"ino"`
	MTime   int64  `json:"mtime"`
	MTimeNS int64  `json:"mtime_ns"`
	CTime   int64  `json:"ctime"`
	CTimeNS int64  `json:"ctime_ns"`
}

type WindowStats struct {
	TotalMessages     uint64            `json:"total_messages"`
	UserMessages      uint64            `json:"user_messages"`
	AssistantMessages uint64            `json:"assistant_messages"`
	ToolResults       uint64            `json:"tool_results"`
	ToolCalls         uint64            `json:"tool_calls"`
	Input             uint64            `json:"input"`
	Output            uint64            `json:"output"`
	CacheRead         uint64            `json:"cache_read"`
	CacheWrite        uint64            `json:"cache_write"`
	Cost              float64           `json:"cost"`
	DisplayRows       map[string]uint64 `json:"display_rows"`
}

func (s WindowStats) MarshalJSON() ([]byte, error) {
	if s.DisplayRows == nil {
		s.DisplayRows = make(map[string]uint64)
	}
	type statsAlias WindowStats
	return json.Marshal(struct {
		*statsAlias
		Cost uint64 `json:"cost"`
	}{statsAlias: (*statsAlias)(&s), Cost: math.Float64bits(s.Cost)})
}
func (s *WindowStats) UnmarshalJSON(data []byte) error {
	var value struct {
		TotalMessages     uint64            `json:"total_messages"`
		UserMessages      uint64            `json:"user_messages"`
		AssistantMessages uint64            `json:"assistant_messages"`
		ToolResults       uint64            `json:"tool_results"`
		ToolCalls         uint64            `json:"tool_calls"`
		Input             uint64            `json:"input"`
		Output            uint64            `json:"output"`
		CacheRead         uint64            `json:"cache_read"`
		CacheWrite        uint64            `json:"cache_write"`
		Cost              uint64            `json:"cost"`
		DisplayRows       map[string]uint64 `json:"display_rows"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*s = WindowStats{TotalMessages: value.TotalMessages, UserMessages: value.UserMessages, AssistantMessages: value.AssistantMessages, ToolResults: value.ToolResults, ToolCalls: value.ToolCalls, Input: value.Input, Output: value.Output, CacheRead: value.CacheRead, CacheWrite: value.CacheWrite, Cost: math.Float64frombits(value.Cost), DisplayRows: value.DisplayRows}
	return nil
}

type windowSnapshot struct {
	Version               uint32             `json:"version"`
	Generation            generation         `json:"generation"`
	Header                string             `json:"header"`
	Start                 uint64             `json:"start"`
	Leaf                  string             `json:"leaf"`
	Thinking              string             `json:"thinking"`
	ThinkingPresent       bool               `json:"thinking_present"`
	Tier                  *types.ServiceTier `json:"tier"`
	TierPresent           bool               `json:"tier_present"`
	Model                 *[2]string         `json:"model"`
	BoundaryModel         *[2]string         `json:"boundary_model"`
	Metadata              []string           `json:"metadata"`
	MessageCount          uint64             `json:"message_count"`
	CompactionCount       uint64             `json:"compaction_count"`
	Stats                 WindowStats        `json:"stats"`
	FirstUser             json.RawMessage    `json:"first_user"`
	Goal                  *types.GoalState   `json:"goal"`
	AnthropicWarningShown bool               `json:"anthropic_warning_shown"`
	NonBootstrap          bool               `json:"non_bootstrap"`
	RetainedWholeFile     bool               `json:"retained_whole_file"`
}

func (s windowSnapshot) MarshalJSON() ([]byte, error) {
	if s.Metadata == nil {
		s.Metadata = []string{}
	}
	type snapshotAlias windowSnapshot
	return json.Marshal(snapshotAlias(s))
}

type WindowReadStats struct {
	JSONLBytes  uint64      `json:"jsonlBytes"`
	JSONLRanges [][2]uint64 `json:"jsonlRanges"`
	CacheBytes  uint64      `json:"cacheBytes"`
	CacheHit    bool        `json:"cacheHit"`
}

var windowSnapshots = struct {
	sync.Mutex
	values map[string]windowSnapshot
}{values: make(map[string]windowSnapshot)}

func cachePath(path string) string {
	ext := filepath.Ext(path)
	return strings.TrimSuffix(path, ext) + ".window-cache.json"
}
func generationFromInfo(info os.FileInfo) generation {
	g := generation{Length: uint64(info.Size()), MTime: info.ModTime().Unix(), MTimeNS: int64(info.ModTime().Nanosecond())}
	value := reflect.ValueOf(info.Sys())
	if value.IsValid() && value.Kind() == reflect.Pointer && !value.IsNil() {
		value = value.Elem()
	}
	field := func(name string) reflect.Value {
		if value.IsValid() && value.Kind() == reflect.Struct {
			v := value.FieldByName(name)
			if v.IsValid() {
				return v
			}
		}
		return reflect.Value{}
	}
	if v := field("Dev"); v.IsValid() {
		g.Device = v.Uint()
	}
	if v := field("Ino"); v.IsValid() {
		g.Inode = v.Uint()
	}
	for _, name := range []string{"Ctim", "Ctimespec"} {
		if v := field(name); v.IsValid() && v.Kind() == reflect.Struct {
			sec, nsec := v.FieldByName("Sec"), v.FieldByName("Nsec")
			if sec.IsValid() {
				g.CTime = sec.Int()
			}
			if nsec.IsValid() {
				g.CTimeNS = nsec.Int()
			}
			break
		}
	}
	return g
}
func generationForFile(file *os.File, path string) (generation, error) {
	fileInfo, err := file.Stat()
	if err != nil {
		return generation{}, err
	}
	pathInfo, err := os.Stat(path)
	if err != nil {
		return generation{}, err
	}
	if !os.SameFile(fileInfo, pathInfo) {
		return generation{}, errors.New("session path no longer names the open file")
	}
	return generationFromInfo(fileInfo), nil
}
func validGeneration(g generation, file *os.File, path string) bool {
	current, err := generationForFile(file, path)
	return err == nil && current == g
}

func loadWindowSnapshot(path string, file *os.File, stats *WindowReadStats) *windowSnapshot {
	windowSnapshots.Lock()
	live, ok := windowSnapshots.values[path]
	windowSnapshots.Unlock()
	if ok {
		if live.Version == windowSnapshotVersion && validGeneration(live.Generation, file, path) {
			if data, err := json.Marshal(live); err == nil {
				stats.CacheBytes += uint64(len(data))
			}
			return &live
		}
		windowSnapshots.Lock()
		delete(windowSnapshots.values, path)
		windowSnapshots.Unlock()
	}
	data, err := os.ReadFile(cachePath(path))
	if err != nil {
		return nil
	}
	stats.CacheBytes += uint64(len(data))
	var snapshot windowSnapshot
	if !validSnapshotFields(data) || decodeWindowSnapshot(data, &snapshot) != nil || snapshot.Version != windowSnapshotVersion || !validGeneration(snapshot.Generation, file, path) {
		return nil
	}
	if bytes.Equal(bytes.TrimSpace(snapshot.FirstUser), []byte("null")) {
		snapshot.FirstUser = nil
	}
	windowSnapshots.Lock()
	windowSnapshots.values[path] = snapshot
	windowSnapshots.Unlock()
	return &snapshot
}

// Ignore unknown field names exactly as serde does; encoding/json otherwise
// treats differently cased names as aliases for known fields.
func decodeWindowSnapshot(data []byte, snapshot *windowSnapshot) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, nested := range []struct {
		name string
		keys string
	}{
		{"generation", "len dev ino mtime mtime_ns ctime ctime_ns"},
		{"stats", "total_messages user_messages assistant_messages tool_results tool_calls input output cache_read cache_write cost display_rows"},
	} {
		var value map[string]json.RawMessage
		if err := json.Unmarshal(fields[nested.name], &value); err != nil {
			return err
		}
		allowed := " " + nested.keys + " "
		for key := range value {
			if !strings.Contains(allowed, " "+key+" ") {
				delete(value, key)
			}
		}
		fields[nested.name], _ = json.Marshal(value)
	}
	allowed := " version generation header start leaf thinking thinking_present tier tier_present model boundary_model metadata message_count compaction_count stats first_user goal anthropic_warning_shown non_bootstrap retained_whole_file "
	for key := range fields {
		if !strings.Contains(allowed, " "+key+" ") {
			delete(fields, key)
		}
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, snapshot)
}

// Serde rejects missing or null non-optional snapshot fields. encoding/json
// otherwise silently replaces them with zero values and can serve a truncated cache.
func validSnapshotFields(data []byte) bool {
	var snapshot map[string]json.RawMessage
	if json.Unmarshal(data, &snapshot) != nil {
		return false
	}
	required := func(fields map[string]json.RawMessage, names ...string) bool {
		for _, name := range names {
			value, ok := fields[name]
			if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return false
			}
		}
		return true
	}
	if !required(snapshot, "version", "generation", "header", "start", "leaf", "thinking", "thinking_present", "tier_present", "metadata", "message_count", "compaction_count", "stats", "non_bootstrap") {
		return false
	}
	for _, name := range []string{"anthropic_warning_shown", "retained_whole_file"} {
		if value, ok := snapshot[name]; ok && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return false
		}
	}
	var generation, stats map[string]json.RawMessage
	if json.Unmarshal(snapshot["generation"], &generation) != nil || !required(generation, "len", "dev", "ino", "mtime", "mtime_ns", "ctime", "ctime_ns") ||
		json.Unmarshal(snapshot["stats"], &stats) != nil || !required(stats, "total_messages", "user_messages", "assistant_messages", "tool_results", "tool_calls", "input", "output", "cache_read", "cache_write", "cost", "display_rows") {
		return false
	}
	var rows map[string]json.RawMessage
	if json.Unmarshal(stats["display_rows"], &rows) != nil || rows == nil {
		return false
	}
	for _, value := range rows {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return false
		}
	}
	var metadata []json.RawMessage
	if json.Unmarshal(snapshot["metadata"], &metadata) != nil || metadata == nil {
		return false
	}
	for _, value := range metadata {
		var s string
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &s) != nil {
			return false
		}
	}
	if value := snapshot["tier"]; len(value) != 0 && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		var tier types.ServiceTier
		if json.Unmarshal(value, &tier) != nil {
			return false
		}
		switch tier {
		case types.ServiceTierAuto, types.ServiceTierDefault, types.ServiceTierFlex, types.ServiceTierScale, types.ServiceTierPriority:
		default:
			return false
		}
	}
	for _, name := range []string{"model", "boundary_model"} {
		value := snapshot[name]
		if len(value) == 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			continue
		}
		var pair []json.RawMessage
		if json.Unmarshal(value, &pair) != nil || len(pair) != 2 {
			return false
		}
		for _, item := range pair {
			var s string
			if bytes.Equal(bytes.TrimSpace(item), []byte("null")) || json.Unmarshal(item, &s) != nil {
				return false
			}
		}
	}
	return true
}

func evictLiveWindowSnapshot(path string) {
	windowSnapshots.Lock()
	delete(windowSnapshots.values, path)
	windowSnapshots.Unlock()
}
func saveWindowSnapshot(path string, snapshot windowSnapshot) error {
	temp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".window-cache-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	ok := false
	defer func() {
		_ = temp.Close()
		if !ok {
			_ = os.Remove(tempName)
		}
	}()
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if _, err = temp.Write(data); err != nil {
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tempName, cachePath(path)); err != nil {
		return err
	}
	ok = true
	windowSnapshots.Lock()
	windowSnapshots.values[path] = snapshot
	windowSnapshots.Unlock()
	return nil
}
func FlushWindowCache(path string) error {
	windowSnapshots.Lock()
	snapshot, ok := windowSnapshots.values[path]
	windowSnapshots.Unlock()
	if !ok {
		return nil
	}
	return saveWindowSnapshot(path, snapshot)
}
func fileTailIsNewline(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	if info.Size() == 0 {
		return false, nil
	}
	var b [1]byte
	if _, err = f.ReadAt(b[:], info.Size()-1); err != nil {
		return false, err
	}
	return b[0] == '\n', nil
}

// AppendCached appends durable JSONL and advances a certified snapshot only under the session lease.
func AppendCached(path string, payload []byte, ownership AppendOwnership) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() > 0 {
		newline, e := fileTailIsNewline(path)
		if e != nil {
			return e
		}
		if !newline {
			if _, err = file.Write([]byte{'\n'}); err != nil {
				return err
			}
		}
	}
	if _, err = file.Write(payload); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if ownership != SessionLeaseHeld || !bytes.HasSuffix(payload, []byte{'\n'}) || !utf8.Valid(payload) {
		windowSnapshots.Lock()
		delete(windowSnapshots.values, path)
		windowSnapshots.Unlock()
		return nil
	}
	generation, err := generationForFile(file, path)
	if err != nil {
		return nil
	}
	text := string(payload)
	windowSnapshots.Lock()
	defer windowSnapshots.Unlock()
	snapshot, ok := windowSnapshots.values[path]
	if !ok {
		return nil
	}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		var entry types.FileEntry
		if json.Unmarshal([]byte(line), &entry) != nil {
			delete(windowSnapshots.values, path)
			return nil
		}
		if entry.ParentID == nil || *entry.ParentID != snapshot.Leaf || (!entry.Unknown && (entry.Type == "compaction" || entry.Type == "child_usage_attributed")) || entry.ID == "" || entry.ID == snapshot.Leaf {
			delete(windowSnapshots.values, path)
			return nil
		}
		snapshot.Leaf = entry.ID
		updateWindowSnapshot(&snapshot, entry)
	}
	snapshot.Generation = generation
	windowSnapshots.values[path] = snapshot
	return nil
}

func entryString(fields map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(fields[key], &s)
	return s
}
func entryBool(fields map[string]json.RawMessage, key string) bool {
	var b bool
	_ = json.Unmarshal(fields[key], &b)
	return b
}
func updateWindowSnapshot(snapshot *windowSnapshot, entry types.FileEntry) {
	if entry.Unknown {
		snapshot.NonBootstrap = true
		return
	}
	fields := entry.Fields.Values
	if entry.Type != "session" && entry.Type != "model_change" && entry.Type != "thinking_level_change" && entry.Type != "service_tier_change" {
		snapshot.NonBootstrap = true
	}
	if entry.Type == "custom" {
		customType := entryString(fields, "customType")
		var data map[string]json.RawMessage
		_ = json.Unmarshal(fields["data"], &data)
		if customType == AnthropicWarningShownCustomType && entryBool(data, "shown") {
			snapshot.AnthropicWarningShown = true
		}
		if customType == GoalStateCustomType {
			var persisted any
			if json.Unmarshal(fields["data"], &persisted) == nil && IsPersistedGoalState(persisted) {
				var state types.GoalState
				if json.Unmarshal(fields["data"], &state) == nil {
					state = NormalizeGoalState(state)
					snapshot.Goal = &state
				}
			}
		}
	}
	switch entry.Type {
	case "thinking_level_change":
		snapshot.Thinking = entryString(fields, "thinkingLevel")
		snapshot.ThinkingPresent = true
	case "service_tier_change":
		var tier *types.ServiceTier
		_ = json.Unmarshal(fields["serviceTier"], &tier)
		snapshot.Tier = tier
		snapshot.TierPresent = true
	case "model_change":
		snapshot.Model = &[2]string{entryString(fields, "provider"), entryString(fields, "modelId")}
	case "message":
		snapshot.MessageCount++
		var message map[string]json.RawMessage
		_ = json.Unmarshal(fields["message"], &message)
		role := entryString(message, "role")
		if role == "assistant" {
			snapshot.Model = &[2]string{entryString(message, "provider"), entryString(message, "model")}
		}
		if len(snapshot.FirstUser) == 0 && role == "user" {
			snapshot.FirstUser = append(json.RawMessage(nil), fields["message"]...)
		}
	}
}
func dataBytes(data map[string]json.RawMessage) []byte {
	b, err := json.Marshal(data)
	if err != nil {
		return nil
	}
	return b
}
