package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	ScopedModels           json.RawMessage `json:",omitzero"`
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

// ReadSessionInfo reads listing metadata from the transcript database.
func ReadSessionInfo(ref string) (SessionInfo, bool) {
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		return SessionInfo{}, false
	}
	return readTranscriptInfo(transcripts, ref)
}

func readTranscriptInfo(transcripts *core.Transcripts, ref string) (SessionInfo, bool) {
	info, err := PrecomputeInfo(transcripts, core.SessionIDFromRef(ref))
	return info, err == nil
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
