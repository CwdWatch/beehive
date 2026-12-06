package core

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const CurrentSessionVersion uint32 = 3
const AnthropicWarningShownCustomType = "anthropic_subscription_warning_shown"

var ContentEntryTypes = []string{"message", "custom_message", "custom", "model_change", "thinking_level_change", "service_tier_change", "session_info", "label", "compaction", "branch_summary"}

type SessionContext struct {
	Messages      []types.AgentMessage
	ThinkingLevel string
	ServiceTier   *types.ServiceTier
	Model         *[2]string
}

func emptySessionContext() SessionContext { return SessionContext{ThinkingLevel: "off"} }
func BuildSessionContext(entries []types.FileEntry, leafID *string) SessionContext {
	return buildSessionContext(entries, leafID)
}
func buildSessionContext(entries []types.FileEntry, leafID *string) SessionContext {
	byID := make(map[string]int, len(entries))
	for i, entry := range entries {
		if entry.ID != "" {
			byID[entry.ID] = i
		}
	}
	leafIndex := -1
	if leafID == nil || *leafID == "" {
		leafIndex = len(entries) - 1
	} else if i, ok := byID[*leafID]; ok {
		leafIndex = i
	}
	if leafIndex < 0 {
		return emptySessionContext()
	}
	path := make([]int, 0)
	visited := make(map[int]bool)
	for index := leafIndex; index >= 0 && !visited[index]; {
		visited[index] = true
		path = append(path, index)
		parent := entries[index].ParentID
		if parent == nil {
			break
		}
		next, ok := byID[*parent]
		if !ok {
			break
		}
		index = next
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	context := emptySessionContext()
	compactionPos := -1
	for pos, index := range path {
		entry := entries[index]
		if entry.Unknown {
			continue
		}
		switch entry.Type {
		case "thinking_level_change":
			context.ThinkingLevel = rawString(entry.Fields.Values, "thinkingLevel")
		case "service_tier_change":
			var tier *types.ServiceTier
			_ = json.Unmarshal(entry.Fields.Values["serviceTier"], &tier)
			context.ServiceTier = tier
		case "model_change":
			context.Model = &[2]string{rawString(entry.Fields.Values, "provider"), rawString(entry.Fields.Values, "modelId")}
		case "message":
			if entryRole(entry) == "assistant" {
				var msg struct {
					Provider string `json:"provider"`
					Model    string `json:"model"`
				}
				_ = json.Unmarshal(entry.Fields.Values["message"], &msg)
				context.Model = &[2]string{msg.Provider, msg.Model}
			}
		case "compaction":
			compactionPos = pos
		}
	}
	newestDigestPos, newestKernelPos := -1, -1
	var newestDigestID, newestKernelID *string
	for pos := len(path) - 1; pos >= 0; pos-- {
		entry := entries[path[pos]]
		if entry.Unknown || entry.Type != "custom_message" {
			continue
		}
		kind := rawString(entry.Fields.Values, "customType")
		if newestDigestPos < 0 && kind == "harness_digest" {
			newestDigestPos = pos
			if entry.ID != "" {
				id := entry.ID
				newestDigestID = &id
			}
		}
		if newestKernelPos < 0 && kind == IPYTHON_STATE_CUSTOM_TYPE {
			newestKernelPos = pos
			if entry.ID != "" {
				id := entry.ID
				newestKernelID = &id
			}
		}
	}
	compactionIndex := -1
	if compactionPos >= 0 {
		compactionIndex = path[compactionPos]
	}
	snapshotDigest := false
	if compactionIndex >= 0 && len(entries[compactionIndex].Fields.Values["harnessDigest"]) > 0 && string(entries[compactionIndex].Fields.Values["harnessDigest"]) != "null" && (newestDigestPos < 0 || newestDigestPos < compactionPos) {
		snapshotDigest = true
	}
	keepDigestID := newestDigestID
	if snapshotDigest {
		keepDigestID = nil
	}
	summaryYieldsSnapshot := newestDigestPos >= 0 && compactionPos >= 0 && newestDigestPos > compactionPos
	appendMessage := func(entry types.FileEntry, target *[]types.AgentMessage) {
		if entry.Unknown {
			return
		}
		switch entry.Type {
		case "message":
			var message types.AgentMessage
			if json.Unmarshal(entry.Fields.Values["message"], &message) == nil {
				*target = append(*target, message)
			}
		case "custom_message":
			kind := rawString(entry.Fields.Values, "customType")
			if kind == "harness_digest" && (keepDigestID == nil || entry.ID != *keepDigestID) {
				return
			}
			if kind == IPYTHON_STATE_CUSTOM_TYPE && (newestKernelID == nil || entry.ID != *newestKernelID) {
				return
			}
			*target = append(*target, customMessageAgentMessage(entry))
		case "branch_summary":
			summary := rawString(entry.Fields.Values, "summary")
			if summary != "" {
				*target = append(*target, makeAgentMessage("branchSummary", map[string]any{"summary": summary, "fromId": rawString(entry.Fields.Values, "fromId"), "timestamp": TimestampToMillis(entry.Timestamp)}))
			}
		}
	}
	if compactionPos >= 0 {
		compaction := entries[path[compactionPos]]
		firstKept := rawString(compaction.Fields.Values, "firstKeptEntryId")
		retained := make([]types.AgentMessage, 0)
		found := false
		for _, index := range path[:compactionPos] {
			entry := entries[index]
			if entry.ID == firstKept {
				found = true
			}
			if found {
				appendMessage(entry, &retained)
			}
		}
		for i := range retained {
			stripPythonContextNote(&retained[i])
		}
		summary := rawString(compaction.Fields.Values, "summary")
		if !(summary == "" && firstKept == "") {
			var tokens uint64
			_ = json.Unmarshal(compaction.Fields.Values["tokensBefore"], &tokens)
			fields := map[string]any{"summary": summary, "tokensBefore": tokens, "retainedMessageCount": uint64(len(retained)), "timestamp": TimestampToMillis(compaction.Timestamp)}
			for key := range map[string]bool{"customInstructions": true, "remote": true} {
				if raw := compaction.Fields.Values[key]; len(raw) > 0 && string(raw) != "null" {
					fields[key] = json.RawMessage(raw)
				}
			}
			if !summaryYieldsSnapshot {
				if digest := compaction.Fields.Values["harnessDigest"]; len(digest) > 0 && string(digest) != "null" {
					fields["harnessDigest"] = json.RawMessage(digest)
					if fingerprint := compaction.Fields.Values["harnessStateFingerprint"]; len(fingerprint) > 0 && string(fingerprint) != "null" {
						fields["harnessStateFingerprint"] = json.RawMessage(fingerprint)
					}
				}
			}
			context.Messages = append(context.Messages, makeAgentMessage("compactionSummary", fields))
		}
		context.Messages = append(context.Messages, retained...)
		for _, index := range path[compactionPos+1:] {
			appendMessage(entries[index], &context.Messages)
		}
	} else {
		for _, index := range path {
			appendMessage(entries[index], &context.Messages)
		}
	}
	return context
}
func stripPythonContextNote(message *types.AgentMessage) {
	if message.Role != "toolResult" {
		return
	}
	var fields types.OrderedObject
	if json.Unmarshal(message.Raw, &fields) != nil {
		return
	}
	var toolName string
	_ = json.Unmarshal(fields.Values["toolName"], &toolName)
	if toolName != "python_repl" {
		return
	}
	var details types.OrderedObject
	if json.Unmarshal(fields.Values["details"], &details) != nil {
		return
	}
	cleanDetails := types.NewOrderedObject()
	for _, key := range details.Keys {
		if key != "contextNote" {
			cleanDetails.Set(key, details.Values[key])
		}
	}
	fields.Set("details", mustMarshalObject(cleanDetails))
	message.Raw = mustMarshalObject(fields)
}
func customMessageAgentMessage(entry types.FileEntry) types.AgentMessage {
	fields := entry.Fields.Values
	var display bool
	_ = json.Unmarshal(fields["display"], &display)
	payload := map[string]any{"customType": rawString(fields, "customType"), "display": display, "timestamp": TimestampToMillis(entry.Timestamp)}
	if len(fields["content"]) > 0 {
		payload["content"] = json.RawMessage(fields["content"])
	}
	if len(fields["details"]) > 0 && string(fields["details"]) != "null" {
		payload["details"] = json.RawMessage(fields["details"])
	}
	return makeAgentMessage("custom", payload)
}

func makeAgentMessage(role string, value any) types.AgentMessage {
	data, _ := json.Marshal(value)
	var fields types.OrderedObject
	_ = json.Unmarshal(data, &fields)
	fields.Set("role", mustMarshalObject(json.RawMessage(`"`+role+`"`)))
	// The role must lead the serialized object, matching the wire discriminator order.
	keys := append([]string{"role"}, fields.Keys...)
	ordered := types.NewOrderedObject()
	for _, key := range keys {
		if key == "role" {
			ordered.Set(key, mustMarshalObject(role))
		} else {
			ordered.Set(key, fields.Values[key])
		}
	}
	return types.AgentMessage{Role: role, Raw: mustMarshalObject(ordered)}
}
func TimestampToMillis(timestamp string) uint64 {
	if len(timestamp) < 19 {
		return 0
	}
	parseInt := func(value string) (int64, bool) { n, err := strconv.ParseInt(value, 10, 64); return n, err == nil }
	year, okYear := parseInt(timestamp[0:4])
	month, okMonth := parseInt(timestamp[5:7])
	day, okDay := parseInt(timestamp[8:10])
	hour, okHour := parseInt(timestamp[11:13])
	minute, okMinute := parseInt(timestamp[14:16])
	second, okSecond := parseInt(timestamp[17:19])
	if !okYear || !okMonth || !okDay || !okHour || !okMinute || !okSecond || month < 1 || month > 12 || day < 1 || day > 31 {
		return 0
	}
	millis := time.Date(int(year), time.Month(month), int(day), int(hour), int(minute), int(second), 0, time.UTC).UnixMilli()
	rest := timestamp[19:]
	if strings.HasPrefix(rest, ".") {
		end := 1
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		fraction := rest[1:end]
		if len(fraction) > 3 {
			fraction = fraction[:3]
		}
		if value, err := strconv.ParseInt(fraction, 10, 64); err == nil {
			millis += value
		}
		rest = rest[end:]
	}
	if strings.HasPrefix(rest, "+") || strings.HasPrefix(rest, "-") {
		sign := int64(1)
		if rest[0] == '-' {
			sign = -1
		}
		zone := rest[1:]
		zone = strings.TrimSuffix(zone, "Z")
		hoursText, minutesText := "", "0"
		if strings.Contains(zone, ":") {
			parts := strings.SplitN(zone, ":", 2)
			hoursText, minutesText = parts[0], parts[1]
		} else if len(zone) > 2 {
			hoursText, minutesText = zone[:2], zone[2:]
		} else {
			hoursText = zone
		}
		hours, e1 := strconv.ParseInt(hoursText, 10, 64)
		minutes, e2 := strconv.ParseInt(minutesText, 10, 64)
		if e1 != nil || e2 != nil {
			return 0
		}
		millis -= sign * (hours*3_600_000 + minutes*60_000)
	}
	if millis < 0 {
		return 0
	}
	return uint64(millis)
}

// ParseSessionEntries parses session JSONL content into file entries.
func ParseSessionEntries(content string) []types.FileEntry { return parseSessionEntries(content) }

func parseSessionEntries(content string) []types.FileEntry {
	var entries []types.FileEntry
	for _, line := range strings.Split(strings.TrimSpace(content), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry types.FileEntry
		if json.Unmarshal([]byte(line), &entry) == nil {
			entries = append(entries, entry)
		}
	}
	applyChildUsageAttributions(entries)
	return entries
}
func applyChildUsageAttributions(entries []types.FileEntry) {
	assistantIndex := make(map[string]int)
	for i, entry := range entries {
		if entry.Type == "message" && entryRole(entry) == "assistant" && entry.ID != "" {
			assistantIndex[entry.ID] = i
		}
	}
	for _, attribution := range entries {
		if attribution.Type != "child_usage_attributed" {
			continue
		}
		target := rawString(attribution.Fields.Values, "targetId")
		index, ok := assistantIndex[target]
		if !ok {
			continue
		}
		var message types.OrderedObject
		if json.Unmarshal(entries[index].Fields.Values["message"], &message) == nil {
			message.Set("usage", attribution.Fields.Values["aggregateUsage"])
			entries[index].Fields.Set("message", mustMarshalObject(message))
		}
	}
}
func applySessionChildUsageAttributions(entries []types.FileEntry, metadata []string) {
	applyWindowAttributions(entries, metadata)
}
func timeJsonRaw(ms uint64) json.RawMessage { b, _ := json.Marshal(ms); return b }

// MigrateToCurrentVersion upgrades legacy session rows in place and reports whether they changed.
func MigrateToCurrentVersion(entries []types.FileEntry) bool {
	version := uint32(1)
	for _, entry := range entries {
		if entry.Type == "session" {
			var v uint32
			if json.Unmarshal(entry.Fields.Values["version"], &v) == nil && v > 0 {
				version = v
			}
			break
		}
	}
	if version >= CurrentSessionVersion {
		return false
	}
	if version < 2 {
		migrateSessionV1ToV2(entries)
	}
	if version < 3 {
		migrateSessionV2ToV3(entries)
	}
	return true
}
func migrateSessionV1ToV2(entries []types.FileEntry) {
	ids := make(map[string]int)
	var previous *string
	type compactionFix struct{ position, target int }
	var fixes []compactionFix
	for position := range entries {
		entry := &entries[position]
		if entry.Type == "session" {
			entry.Fields.Set("version", mustMarshalObject(uint32(2)))
			continue
		}
		id := GenerateID(ids)
		ids[id] = position
		if !entry.Unknown {
			entry.Fields.Set("id", mustMarshalObject(id))
			if previous == nil {
				entry.Fields.Set("parentId", json.RawMessage("null"))
			} else {
				entry.Fields.Set("parentId", mustMarshalObject(*previous))
			}
			entry.ID = id
			if previous == nil {
				entry.ParentID = nil
			} else {
				p := *previous
				entry.ParentID = &p
			}
		}
		previous = &id
		if entry.Type == "compaction" {
			var details map[string]json.RawMessage
			if json.Unmarshal(entry.Fields.Values["details"], &details) == nil {
				var index uint64
				if json.Unmarshal(details["firstKeptEntryIndex"], &index) == nil {
					fixes = append(fixes, compactionFix{position, int(index)})
				}
			}
		}
	}
	for _, fix := range fixes {
		if fix.target < 0 || fix.target >= len(entries) {
			continue
		}
		id := entries[fix.target].ID
		if id == "" {
			continue
		}
		entries[fix.position].Fields.Set("firstKeptEntryId", mustMarshalObject(id))
	}
}
func migrateSessionV2ToV3(entries []types.FileEntry) {
	for i := range entries {
		if entries[i].Type == "session" {
			entries[i].Fields.Set("version", mustMarshalObject(uint32(3)))
		}
	}
}
func LoadSessionEntriesFromContent(content string) []types.FileEntry {
	return parseSessionEntries(content)
}
