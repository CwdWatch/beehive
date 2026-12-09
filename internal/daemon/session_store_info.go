package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/core"
)

// SessionInfo contains metadata used to list a persisted session.
type SessionInfo struct {
	Path                   string
	ID                     string
	Cwd                    string
	Name                   *string
	State                  *string
	Model                  *[2]string
	ThinkingLevel          *string
	AutoCompactionEnabled  *bool
	ScopedModels           json.RawMessage
	ParentSessionPath      *string
	RLMDepth               uint32
	Created                string
	Modified               string
	MessageCount           int
	FirstMessage           string
	Usage                  *SessionUsageSummary
	DeletedDescendantUsage *SessionUsageSummary
}

func cloneSessionInfo(info SessionInfo) SessionInfo {
	cloneString := func(value *string) *string {
		if value == nil {
			return nil
		}
		v := *value
		return &v
	}
	info.Name = cloneString(info.Name)
	info.State = cloneString(info.State)
	info.ThinkingLevel = cloneString(info.ThinkingLevel)
	info.ParentSessionPath = cloneString(info.ParentSessionPath)
	if info.Model != nil {
		model := *info.Model
		info.Model = &model
	}
	cloneUsage := func(value *SessionUsageSummary) *SessionUsageSummary {
		if value == nil {
			return nil
		}
		v := *value
		if value.CostBreakdown != nil {
			cost := *value.CostBreakdown
			v.CostBreakdown = &cost
		}
		return &v
	}
	info.Usage = cloneUsage(info.Usage)
	info.DeletedDescendantUsage = cloneUsage(info.DeletedDescendantUsage)
	return info
}

// ReadSessionInfo reads a session's listing metadata, reusing a certified in-process prefix.
func ReadSessionInfo(path string) (SessionInfo, bool) {
	f, err := os.Open(path)
	if err != nil {
		return SessionInfo{}, false
	}
	defer f.Close()
	info, behind := readSessionInfoHandle(f, path)
	if info.Path != "" && behind {
		PersistInfoSidecar(path)
	}
	return info, info.Path != ""
}

type sessionInfoGeneration struct {
	file       os.FileInfo
	changeTime int64
}

func generationOf(f *os.File) (sessionInfoGeneration, bool) {
	info, err := f.Stat()
	return sessionInfoGenerationFromInfo(info), err == nil
}
func sessionInfoGenerationFromInfo(info os.FileInfo) sessionInfoGeneration {
	return sessionInfoGeneration{file: info, changeTime: sessionFileChangeTime(info)}
}
func (g sessionInfoGeneration) same(other sessionInfoGeneration) bool {
	return g.file != nil && other.file != nil && os.SameFile(g.file, other.file) && g.file.Size() == other.file.Size() && g.file.ModTime().Equal(other.file.ModTime()) && g.changeTime == other.changeTime
}
func sessionFileChangeTime(info os.FileInfo) int64 {
	if info == nil {
		return 0
	}
	value := reflect.ValueOf(info.Sys())
	for value.IsValid() && value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return 0
		}
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return 0
	}
	for _, name := range []string{"Ctim", "Ctimespec"} {
		field := value.FieldByName(name)
		if !field.IsValid() || field.Kind() != reflect.Struct {
			continue
		}
		sec := field.FieldByName("Sec")
		if !sec.IsValid() {
			sec = field.FieldByName("Tv_sec")
		}
		nsec := field.FieldByName("Nsec")
		if !nsec.IsValid() {
			nsec = field.FieldByName("Tv_nsec")
		}
		if sec.IsValid() && nsec.IsValid() && sec.CanInt() && nsec.CanInt() {
			return sec.Int()*1_000_000_000 + nsec.Int()
		}
	}
	return 0
}
func (g sessionInfoGeneration) sameFile(other sessionInfoGeneration) bool {
	return g.file != nil && other.file != nil && os.SameFile(g.file, other.file)
}

type sessionInfoAccumulator struct {
	info          SessionInfo
	lastActivity  uint64
	usageRows     []sessionUsageRow
	usageIndex    map[string]int
	attributedIDs map[string]struct{}
	attributed    Usage
	billed        Usage
}
type cachedSessionInfo struct {
	generation sessionInfoGeneration
	offset     int64
	tail       []byte
	acc        sessionInfoAccumulator
	info       *SessionInfo
}

var sessionInfoCache = struct {
	sync.Mutex
	states       map[string]*cachedSessionInfo
	order        []string
	usageEntries int
}{states: make(map[string]*cachedSessionInfo)}

const maxSessionInfoCacheStates = 4096
const maxSessionInfoUsageEntries = 400000
const sessionInfoTailBytes = 16

func (a sessionInfoAccumulator) clone() sessionInfoAccumulator {
	out := a
	out.usageRows = append([]sessionUsageRow(nil), a.usageRows...)
	out.usageIndex = make(map[string]int, len(a.usageIndex))
	for k, v := range a.usageIndex {
		out.usageIndex[k] = v
	}
	out.attributedIDs = make(map[string]struct{}, len(a.attributedIDs))
	for k := range a.attributedIDs {
		out.attributedIDs[k] = struct{}{}
	}
	return out
}
func (c *cachedSessionInfo) cloneForResume() *cachedSessionInfo {
	return &cachedSessionInfo{generation: c.generation, offset: c.offset, tail: append([]byte(nil), c.tail...), acc: c.acc.clone()}
}
func (c *cachedSessionInfo) retained() int { return len(c.acc.usageRows) + len(c.acc.attributedIDs) }
func touchSessionInfo(path string) {
	for i, p := range sessionInfoCache.order {
		if p == path {
			sessionInfoCache.order = append(sessionInfoCache.order[:i], sessionInfoCache.order[i+1:]...)
			break
		}
	}
	sessionInfoCache.order = append(sessionInfoCache.order, path)
}

func dropSessionInfoLocked(path string) {
	if cached := sessionInfoCache.states[path]; cached != nil {
		sessionInfoCache.usageEntries -= cached.retained()
		delete(sessionInfoCache.states, path)
	}
	for i, p := range sessionInfoCache.order {
		if p == path {
			sessionInfoCache.order = append(sessionInfoCache.order[:i], sessionInfoCache.order[i+1:]...)
			break
		}
	}
}
func storeSessionInfo(path string, c *cachedSessionInfo) {
	sessionInfoCache.Lock()
	defer sessionInfoCache.Unlock()
	if old := sessionInfoCache.states[path]; old != nil {
		sessionInfoCache.usageEntries -= old.retained()
	}
	sessionInfoCache.states[path] = c
	sessionInfoCache.usageEntries += c.retained()
	touchSessionInfo(path)
	for len(sessionInfoCache.order) > maxSessionInfoCacheStates || sessionInfoCache.usageEntries > maxSessionInfoUsageEntries {
		old := sessionInfoCache.order[0]
		sessionInfoCache.order = sessionInfoCache.order[1:]
		if value := sessionInfoCache.states[old]; value != nil {
			sessionInfoCache.usageEntries -= value.retained()
			delete(sessionInfoCache.states, old)
		}
	}
}
func getCachedSessionInfo(path string, generation sessionInfoGeneration) (SessionInfo, bool) {
	sessionInfoCache.Lock()
	defer sessionInfoCache.Unlock()
	cached := sessionInfoCache.states[path]
	if cached == nil || cached.info == nil || !cached.generation.same(generation) || cached.offset != generation.file.Size() {
		return SessionInfo{}, false
	}
	touchSessionInfo(path)
	return cloneSessionInfo(*cached.info), true
}

func cachedSessionInfoFor(path string, generation sessionInfoGeneration, f *os.File) *cachedSessionInfo {
	sessionInfoCache.Lock()
	defer sessionInfoCache.Unlock()
	c := sessionInfoCache.states[path]
	if c == nil {
		return nil
	}
	if c.generation.same(generation) {
		touchSessionInfo(path)
		return c.cloneForResume()
	}
	if !c.generation.sameFile(generation) || generation.file.Size() <= c.generation.file.Size() {
		dropSessionInfoLocked(path)
		return nil
	}
	if c.offset > 0 {
		start := c.offset - int64(len(c.tail))
		if start < 0 {
			start = 0
		}
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			dropSessionInfoLocked(path)
			return nil
		}
		actual := make([]byte, len(c.tail))
		if _, err := io.ReadFull(f, actual); err != nil || !bytes.Equal(actual, c.tail) {
			dropSessionInfoLocked(path)
			return nil
		}
	}
	return c.cloneForResume()
}
func fileDeviceInode(info os.FileInfo) (uint64, uint64, bool) {
	if info == nil {
		return 0, 0, false
	}
	value := reflect.ValueOf(info.Sys())
	for value.IsValid() && value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return 0, 0, false
		}
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return 0, 0, false
	}
	number := func(name string) (uint64, bool) {
		field := value.FieldByName(name)
		if !field.IsValid() {
			return 0, false
		}
		if field.CanUint() {
			return field.Uint(), true
		}
		if field.CanInt() && field.Int() >= 0 {
			return uint64(field.Int()), true
		}
		return 0, false
	}
	dev, okDev := number("Dev")
	ino, okIno := number("Ino")
	return dev, ino, okDev && okIno
}

// loadGrowingInfoSidecar resumes a persisted fold only when the same file grew and its consumed tail matches.
func loadGrowingInfoSidecar(path string, generation sessionInfoGeneration, file *os.File) bool {
	data, err := os.ReadFile(sessionInfoSidecarPath(path))
	if err != nil {
		return false
	}
	var sidecar sessionInfoSidecar
	if json.Unmarshal(data, &sidecar) != nil || sidecar.Version != sessionInfoSidecarVersion {
		return false
	}
	old := sidecar.State.Generation
	currentSize := generation.file.Size()
	state := sidecar.State
	if currentSize <= old.Size || state.Offset < 0 || state.Offset > old.Size || state.Offset > currentSize || len(state.Tail) > sessionInfoTailBytes || len(state.Tail) != min(int(state.Offset), sessionInfoTailBytes) {
		return false
	}
	current, ok := sidecarGeneration(generation)
	if !ok || old.Device != current.Device || old.Inode != current.Inode {
		return false
	}
	if len(state.Tail) > 0 {
		actual := make([]byte, len(state.Tail))
		if _, err = file.ReadAt(actual, state.Offset-int64(len(actual))); err != nil || !bytes.Equal(actual, state.Tail) {
			return false
		}
	}
	cached := &cachedSessionInfo{generation: generation, offset: state.Offset, tail: append([]byte(nil), state.Tail...), acc: sessionInfoAccumulatorFromWire(state.Accumulator)}
	info := finishSessionInfo(cached.acc)
	cached.info = &info
	storeSessionInfo(path, cached)
	return true
}

func readSessionInfoHandle(f *os.File, path string) (SessionInfo, bool) {
	generation, ok := generationOf(f)
	if !ok {
		return SessionInfo{}, false
	}
	if info, ok := getCachedSessionInfo(path, generation); ok {
		return info, false
	}
	state := cachedSessionInfoFor(path, generation, f)
	sidecarBehind := false
	if state == nil {
		loaded := LoadInfoSidecar(path)
		if !loaded {
			loaded = loadGrowingInfoSidecar(path, generation, f)
		}
		if loaded {
			if info, ok := getCachedSessionInfo(path, generation); ok {
				return info, false
			}
			state = cachedSessionInfoFor(path, generation, f)
		}
		sidecarBehind = true
	}
	if state == nil {
		state = &cachedSessionInfo{generation: generation, tail: []byte{}, acc: sessionInfoAccumulator{info: SessionInfo{Path: path}, usageIndex: make(map[string]int), attributedIDs: make(map[string]struct{})}}
	}
	if _, err := f.Seek(state.offset, io.SeekStart); err != nil {
		return SessionInfo{}, false
	}
	reader := bufio.NewReaderSize(io.LimitReader(f, generation.file.Size()-state.offset), 64*1024)
	var torn []byte
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return SessionInfo{}, false
		}
		if len(line) == 0 && err == io.EOF {
			break
		}
		if !utf8.Valid(line) {
			return SessionInfo{}, false
		}
		complete := len(line) > 0 && line[len(line)-1] == '\n'
		raw := line
		if complete {
			raw = raw[:len(raw)-1]
			if len(raw) > 0 && raw[len(raw)-1] == '\r' {
				raw = raw[:len(raw)-1]
			}
		}
		if !complete && err == io.EOF {
			torn = append([]byte(nil), raw...)
			break
		}
		if !foldSessionInfoLine(&state.acc, raw) {
			return SessionInfo{}, false
		}
		state.offset += int64(len(line))
		state.tail = append(state.tail, line...)
		if len(state.tail) > sessionInfoTailBytes {
			state.tail = append([]byte(nil), state.tail[len(state.tail)-sessionInfoTailBytes:]...)
		}
	}
	snapshot := state.acc
	if len(torn) > 0 {
		snapshot = state.acc.clone()
		if !foldSessionInfoLine(&snapshot, torn) {
			return SessionInfo{}, false
		}
	}
	result := finishSessionInfo(snapshot)
	if result.ID == "" {
		return SessionInfo{}, false
	}
	if snapshot.lastActivity == 0 {
		if created, ok := ISOToUnixMS(result.Created); ok {
			result.Modified = ISOFromUnixMS(created)
		} else {
			result.Modified = ""
			if stat, err := f.Stat(); err == nil && !stat.ModTime().Before(time.Unix(0, 0)) {
				result.Modified = stat.ModTime().UTC().Format("2006-01-02T15:04:05.000Z")
			}
		}
	}
	// Only cache a certified full-prefix state; an open message clock is the signal that this fold is complete.
	if _, ok := state.acc.infoHeaderValid(); ok && state.acc.lastActivity > 0 {
		after, good := generationOf(f)
		if good && generation.same(after) {
			if disk, err := os.Stat(path); err == nil && generation.same(sessionInfoGenerationFromInfo(disk)) {
				state.generation = generation
				copyResult := result
				state.info = &copyResult
				storeSessionInfo(path, state)
			}
		}
	}
	return result, sidecarBehind
}
func (a sessionInfoAccumulator) infoHeaderValid() (SessionHeader, bool) {
	if a.info.ID == "" {
		return SessionHeader{}, false
	}
	return SessionHeader{ID: a.info.ID}, true
}
func finishSessionInfo(a sessionInfoAccumulator) SessionInfo {
	if a.info.ID == "" {
		return SessionInfo{}
	}
	if a.info.Modified == "" {
		a.info.Modified = a.info.Created
	}
	if a.info.FirstMessage == "" {
		a.info.FirstMessage = "(no messages)"
	}
	var total Usage
	for _, e := range a.usageRows {
		addSessionUsage(&total, e.usage)
	}
	addSessionUsage(&total, a.billed)
	subtractSessionUsage(&total, a.attributed)
	a.info.Usage = SessionUsageSummaryFrom(total)
	return a.info
}
func sessionISOFromUnixMilliseconds(milliseconds uint64) string {
	const maxInt64 = uint64(^uint64(0) >> 1)
	if milliseconds > maxInt64 {
		milliseconds = maxInt64
	}
	return time.UnixMilli(int64(milliseconds)).UTC().Format("2006-01-02T15:04:05.000Z")
}

func rawJSONString(raw json.RawMessage) (string, bool) {
	var value string
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

func validOptionalString(raw json.RawMessage) bool {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return true
	}
	_, ok := rawJSONString(raw)
	return ok
}

// typedSessionFields rejects duplicate fields as serde's struct decoder does.
// A previous null in an optional field leaves it unset; unknown fields are ignored.
func typedSessionFields(raw []byte, required, optional map[string]bool) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return false
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return false
		}
		key, ok := token.(string)
		if !ok {
			return false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return false
		}
		if required[key] || optional[key] {
			if seen[key] {
				return false
			}
			seen[key] = required[key] || !bytes.Equal(bytes.TrimSpace(value), []byte("null"))
		}
	}
	_, err = decoder.Token()
	return err == nil
}

var sessionEntryRequired = map[string]bool{"type": true, "id": true, "timestamp": true}
var sessionEntryOptional = map[string]bool{"parentId": true, "name": true, "state": true, "provider": true, "modelId": true, "thinkingLevel": true, "cwd": true, "message": true, "targetId": true, "childUsage": true, "aggregateUsage": true}
var sessionMessageOptional = map[string]bool{"role": true, "provider": true, "model": true, "timestamp": true, "usage": true, "content": true}
var sessionUsageFields = map[string]bool{"input": true, "output": true, "cacheRead": true, "cacheWrite": true, "totalTokens": true, "cost": true}
var sessionUsageCostFields = map[string]bool{"input": true, "output": true, "cacheRead": true, "cacheWrite": true, "total": true}

func validTypedSessionUsage(raw json.RawMessage) bool {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return true
	}
	if !typedSessionFields(raw, sessionUsageFields, nil) {
		return false
	}
	var usage map[string]json.RawMessage
	if json.Unmarshal(raw, &usage) != nil {
		return false
	}
	if cost := usage["cost"]; len(cost) > 0 && !typedSessionFields(cost, sessionUsageCostFields, nil) {
		return false
	}
	var decoded core.ScanUsage
	return json.Unmarshal(raw, &decoded) == nil
}

func foldSessionInfoLine(a *sessionInfoAccumulator, line []byte) bool {
	if !typedSessionFields(line, sessionEntryRequired, sessionEntryOptional) {
		return true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(line, &fields) != nil {
		return true
	}
	kind, ok := rawJSONString(fields["type"])
	if !ok {
		return true
	}
	var envelope struct {
		ID        *string         `json:"id"`
		Timestamp *string         `json:"timestamp"`
		ParentID  json.RawMessage `json:"parentId"`
		TargetID  json.RawMessage `json:"targetId"`
	}
	if json.Unmarshal(line, &envelope) != nil || envelope.ID == nil || envelope.Timestamp == nil || !validOptionalString(envelope.ParentID) || !validOptionalString(envelope.TargetID) {
		return true
	}
	var row struct {
		ID             string          `json:"id"`
		Timestamp      string          `json:"timestamp"`
		Cwd            json.RawMessage `json:"cwd"`
		State          json.RawMessage `json:"state"`
		ThinkingLevel  json.RawMessage `json:"thinkingLevel"`
		TargetID       json.RawMessage `json:"targetId"`
		ChildUsage     json.RawMessage `json:"childUsage"`
		AggregateUsage json.RawMessage `json:"aggregateUsage"`
	}
	if json.Unmarshal(line, &row) != nil {
		return true
	}
	if !validTypedSessionUsage(fields["childUsage"]) || !validTypedSessionUsage(fields["aggregateUsage"]) {
		return true
	}
	var message map[string]json.RawMessage
	if raw := fields["message"]; len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if !typedSessionFields(raw, nil, sessionMessageOptional) || json.Unmarshal(raw, &message) != nil || !validTypedSessionUsage(message["usage"]) {
			return true
		}
	}
	switch kind {
	case "session":
		h, err := decodeSessionHeader(line)
		if err != nil {
			return false
		}
		a.info.ID = h.ID
		a.info.Cwd = h.CWD
		a.info.Created = h.Timestamp
		a.info.ParentSessionPath = h.ParentSession
		a.info.RLMDepth = 0
		if h.RLMDepth != nil {
			a.info.RLMDepth = uint32(*h.RLMDepth)
		}
	case "cwd_change":
		if cwd, ok := rawJSONString(row.Cwd); ok {
			a.info.Cwd = cwd
		}
	case "session_info":
		if name, ok := rawJSONString(fields["name"]); ok {
			v := strings.TrimSpace(name)
			if v != "" {
				a.info.Name = &v
			} else {
				a.info.Name = nil
			}
		} else {
			a.info.Name = nil
		}
	case "session_state":
		var state map[string]json.RawMessage
		if json.Unmarshal(fields["state"], &state) == nil {
			if status, ok := rawJSONString(state["status"]); ok {
				if status == "hidden" || status == "sleep" {
					status = "archived"
				}
				a.info.State = &status
			}
		}
	case "model_change":
		provider, providerOK := rawJSONString(fields["provider"])
		model, modelOK := rawJSONString(fields["modelId"])
		if !providerOK || !modelOK {
			return false
		}
		m := [2]string{provider, model}
		a.info.Model = &m
	case "thinking_level_change":
		if level, ok := rawJSONString(row.ThinkingLevel); ok {
			v := strings.TrimSpace(level)
			if v != "" {
				a.info.ThinkingLevel = &v
			}
		}
	case "message":
		var messageUsage *Usage
		if len(message["usage"]) > 0 && !bytes.Equal(bytes.TrimSpace(message["usage"]), []byte("null")) {
			var parsed core.ScanUsage
			if json.Unmarshal(message["usage"], &parsed) != nil {
				return true
			}
			usage := scanCoreUsage(parsed)
			messageUsage = &usage
		}
		a.info.MessageCount++
		role, _ := rawJSONString(message["role"])
		provider, providerOK := rawJSONString(message["provider"])
		model, modelOK := rawJSONString(message["model"])
		if role == "assistant" && providerOK && modelOK {
			m := [2]string{provider, model}
			a.info.Model = &m
		}
		if role == "assistant" && messageUsage != nil {
			if i, ok := a.usageIndex[row.ID]; ok {
				a.usageRows[i].usage = *messageUsage
			} else {
				a.usageIndex[row.ID] = len(a.usageRows)
				a.usageRows = append(a.usageRows, sessionUsageRow{id: row.ID, usage: *messageUsage})
			}
		}
		if role == "user" && a.info.FirstMessage == "" {
			if text := rawMessageText(message["content"]); text != "" {
				a.info.FirstMessage = text
			}
		}
		if role == "user" || role == "assistant" {
			var ms uint64
			if json.Unmarshal(message["timestamp"], &ms) == nil && ms > a.lastActivity {
				a.lastActivity = ms
				a.info.Modified = sessionISOFromUnixMilliseconds(ms)
			}
		}
	case "child_usage_attributed":
		targetID, targetOK := rawJSONString(row.TargetID)
		i, ok := a.usageIndex[targetID]
		if !targetOK || !ok || len(row.ChildUsage) == 0 || len(row.AggregateUsage) == 0 || row.ChildUsage[0] != '{' || row.AggregateUsage[0] != '{' {
			return true
		}
		var child, aggregate Usage
		if json.Unmarshal(row.ChildUsage, &child) != nil || json.Unmarshal(row.AggregateUsage, &aggregate) != nil {
			return true
		}
		if row.ID == "" {
			addSessionUsage(&a.attributed, child)
		} else if _, seen := a.attributedIDs[row.ID]; !seen {
			addSessionUsage(&a.attributed, child)
			a.attributedIDs[row.ID] = struct{}{}
		}
		a.usageRows[i].usage = aggregate
	case "compaction", "branch_summary", "custom":
		if kind == "custom" {
			if customType, _ := rawJSONString(fields["customType"]); customType == "scoped_models_setting" {
				var models []json.RawMessage
				if json.Unmarshal(fields["data"], &models) == nil && models != nil {
					a.info.ScopedModels = append(json.RawMessage(nil), fields["data"]...)
				}
			}
			if customType, _ := rawJSONString(fields["customType"]); customType == "auto_compaction_setting" {
				var enabled bool
				if json.Unmarshal(fields["data"], &enabled) == nil {
					a.info.AutoCompactionEnabled = &enabled
				}
			}
		}
		if billed := core.BilledLine(kind, string(line)); billed != nil {
			addSessionUsage(&a.billed, billedCoreUsage(billed))
		}
	}
	return true
}

func rawMessageText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	texts := make([]string, 0, len(parts))
	for _, rawPart := range parts {
		var part map[string]json.RawMessage
		if json.Unmarshal(rawPart, &part) != nil {
			continue
		}
		kind, _ := rawJSONString(part["type"])
		if text, ok := rawJSONString(part["text"]); kind == "text" && ok && !bytes.Equal(bytes.TrimSpace(part["text"]), []byte("null")) {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, " ")
}

func sameSessionCWD(left, right string) bool {
	absolute, err := filepath.Abs(left)
	if err != nil {
		return left == right
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return left == right
	}
	rightAbsolute, err := filepath.Abs(right)
	if err == nil {
		if rightResolved, resolveErr := filepath.EvalSymlinks(rightAbsolute); resolveErr == nil {
			return resolved == rightResolved
		}
	}
	return resolved == right
}

// FindMostRecentSessionForCWD returns the first newest-first session file for cwd.
func FindMostRecentSessionForCWD(dir, cwd string) (string, bool) {
	for _, s := range listSessions(dir) {
		if s.Cwd != "" && sameSessionCWD(s.Cwd, cwd) {
			return s.Path, true
		}
	}
	return "", false
}

// readSessionInfo adapts the catalog scan's error-returning interface.
func readSessionInfo(path string) (SessionInfo, error) {
	info, ok := ReadSessionInfo(path)
	if !ok {
		return SessionInfo{}, os.ErrInvalid
	}
	return info, nil
}

type sessionUsageRow struct {
	id    string
	usage Usage
}

func addSessionUsage(total *Usage, next Usage) {
	total.Input = saturatingAdd(total.Input, next.Input)
	total.Output = saturatingAdd(total.Output, next.Output)
	total.CacheRead = saturatingAdd(total.CacheRead, next.CacheRead)
	total.CacheWrite = saturatingAdd(total.CacheWrite, next.CacheWrite)
	total.TotalTokens = saturatingAdd(total.TotalTokens, next.TotalTokens)
	total.Cost.Input += next.Cost.Input
	total.Cost.Output += next.Cost.Output
	total.Cost.CacheRead += next.Cost.CacheRead
	total.Cost.CacheWrite += next.Cost.CacheWrite
	total.Cost.Total += next.Cost.Total
}
func subtractSessionUsage(total *Usage, next Usage) {
	total.Input -= min(total.Input, next.Input)
	total.Output -= min(total.Output, next.Output)
	total.CacheRead -= min(total.CacheRead, next.CacheRead)
	total.CacheWrite -= min(total.CacheWrite, next.CacheWrite)
	total.TotalTokens -= min(total.TotalTokens, next.TotalTokens)
	total.Cost.Input = max(0, total.Cost.Input-next.Cost.Input)
	total.Cost.Output = max(0, total.Cost.Output-next.Cost.Output)
	total.Cost.CacheRead = max(0, total.Cost.CacheRead-next.Cost.CacheRead)
	total.Cost.CacheWrite = max(0, total.Cost.CacheWrite-next.Cost.CacheWrite)
	total.Cost.Total = max(0, total.Cost.Total-next.Cost.Total)
}
