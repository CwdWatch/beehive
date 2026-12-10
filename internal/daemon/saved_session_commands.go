package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type NameScope struct {
	ID                string
	Name              string
	Depth             uint32
	ParentSessionID   *string
	ParentSessionPath *string
}

func NameUnavailableError(name string, depth uint32) string {
	return fmt.Sprintf("Agent name %q is unavailable: an agent of that name already exists at depth %d under this parent", name, depth)
}
func ReservationKey(scope NameScope) string {
	parentType, parentValue := "root", ""
	if scope.Depth != 0 {
		if scope.ParentSessionPath != nil {
			parentType = "path"
			parentValue = CanonicalSessionPath(*scope.ParentSessionPath)
		} else if scope.ParentSessionID != nil {
			parentType = "id"
			parentValue = *scope.ParentSessionID
		}
	}
	key, _ := json.Marshal([]any{scope.Depth, parentType, parentValue, scope.Name})
	return string(key)
}

// AppendSavedSessionName persists a session_info update and rewrites the JSONL file atomically.
func AppendSavedSessionName(path, name string) error {
	session, err := OpenSessionFile(path)
	if err != nil {
		return err
	}
	session.AppendSessionInfo(name)
	return session.Rewrite()
}

type SavedDeleteResult struct {
	OK     bool   `json:"ok"`
	Method string `json:"method,omitempty"`
	Error  string `json:"error,omitempty"`
}

// DeleteSessionFile tries the platform trash command, then falls back to unlink.
func DeleteSessionFile(path string) SavedDeleteResult {
	return DeleteSessionFileAfterRemoved(path, func(string) {})
}

// DeleteSessionFileAfterRemoved runs its hook after the file is gone but before artifacts are deleted.
func DeleteSessionFileAfterRemoved(path string, afterRemoved func(string)) SavedDeleteResult {
	runErr := exec.Command("trash", "--", path).Run()
	_, statErr := os.Stat(path)
	var exitErr *exec.ExitError
	removed := errors.As(runErr, &exitErr) && statErr != nil
	if runErr == nil || removed {
		if afterRemoved != nil {
			afterRemoved(path)
		}
		RemoveSessionArtifacts(path)
		return SavedDeleteResult{OK: true, Method: "trash"}
	}
	if info, err := os.Lstat(path); err == nil && info.IsDir() {
		return SavedDeleteResult{Error: fmt.Sprintf("remove %s: is a directory", path)}
	}
	if err := os.Remove(path); err != nil {
		return SavedDeleteResult{Error: err.Error()}
	}
	if afterRemoved != nil {
		afterRemoved(path)
	}
	RemoveSessionArtifacts(path)
	return SavedDeleteResult{OK: true, Method: "unlink"}
}

type familyRow struct {
	id                string
	name              string
	depth             uint32
	parentSessionPath *string
}

func nameScopeFromSummary(raw json.RawMessage, name string) NameScope {
	var summary map[string]any
	_ = json.Unmarshal(raw, &summary)
	depth, _ := summaryUint64(summary, "rlmDepth")
	return NameScope{
		ID:                summaryString(raw, "sessionId"),
		Name:              name,
		Depth:             uint32(depth),
		ParentSessionID:   optionalSummaryString(summary, "parentSessionId"),
		ParentSessionPath: optionalSummaryString(summary, "parentSessionPath"),
	}
}

func optionalSummaryString(summary map[string]any, key string) *string {
	value, ok := summary[key].(string)
	if !ok {
		return nil
	}
	return &value
}

func sameNameParent(row familyRow, scope NameScope) bool {
	if row.depth == 0 && scope.Depth == 0 {
		return true
	}
	if row.depth != scope.Depth || row.parentSessionPath == nil || scope.ParentSessionPath == nil {
		return false
	}
	return CanonicalSessionPath(*row.parentSessionPath) == CanonicalSessionPath(*scope.ParentSessionPath)
}

func (s *Supervisor) familyRows(extraSessionsDir string) []familyRow {
	rows := make([]familyRow, 0)
	s.rosterMu.Lock()
	if s.roster != nil {
		for _, entry := range s.roster.Entries() {
			var summary map[string]any
			_ = json.Unmarshal(entry.Summary, &summary)
			rows = append(rows, familyRow{
				id:                summaryString(entry.Summary, "sessionId"),
				name:              valueOr(optionalSummaryString(summary, "sessionName"), ""),
				depth:             uint32(rowDepth(summary)),
				parentSessionPath: optionalSummaryString(summary, "parentSessionPath"),
			})
		}
	}
	s.rosterMu.Unlock()
	if extraSessionsDir == "" {
		return rows
	}
	for _, info := range listSessions(s.options.AgentDir) {
		if info.RLMDepth != 0 || info.ParentSessionPath != nil {
			continue
		}
		rows = append(rows, familyRow{id: info.ID, name: valueOr(info.Name, ""), depth: 0})
	}
	return rows
}

func (s *Supervisor) sessionsDirPath() string {
	dir, err := SessionsDir(s.options.AgentDir)
	if err != nil {
		return ""
	}
	return dir
}

func (s *Supervisor) assertFamilyNameAvailable(scope NameScope) error {
	for _, row := range s.familyRows(s.sessionsDirPath()) {
		if row.id == scope.ID || row.name != scope.Name {
			continue
		}
		if row.depth == scope.Depth && sameNameParent(row, scope) {
			return errors.New(NameUnavailableError(scope.Name, scope.Depth))
		}
	}
	return nil
}

func (s *Supervisor) savedSessionNameScope(sessionPath, name string) (NameScope, error) {
	canonical := CanonicalSessionPath(sessionPath)
	s.rosterMu.Lock()
	var summary json.RawMessage
	if s.roster != nil {
		if entry := s.roster.BySessionFile(canonical); entry != nil {
			summary = entry.Summary
		}
	}
	s.rosterMu.Unlock()
	if summary != nil {
		return nameScopeFromSummary(summary, name), nil
	}
	info, ok := ReadSessionInfo(sessionPath)
	if !ok {
		return NameScope{}, fmt.Errorf("Session not found: %s", sessionPath)
	}
	return NameScope{ID: info.ID, Name: name, Depth: info.RLMDepth, ParentSessionPath: info.ParentSessionPath}, nil
}

func (s *Supervisor) liveSessionNameScope(activeSessionID, name string) (NameScope, error) {
	s.rosterMu.Lock()
	var summary json.RawMessage
	if s.roster != nil {
		if entry := s.roster.ByActiveSessionID(activeSessionID); entry != nil {
			summary = entry.Summary
		}
	}
	s.rosterMu.Unlock()
	if summary == nil {
		return NameScope{}, fmt.Errorf("Session not found: %s", activeSessionID)
	}
	return nameScopeFromSummary(summary, name), nil
}

func summaryUint64(summary map[string]any, key string) (uint64, bool) {
	switch value := summary[key].(type) {
	case uint64:
		return value, true
	case uint32:
		return uint64(value), true
	case int:
		if value >= 0 {
			return uint64(value), true
		}
	case float64:
		if value >= 0 && value < float64(^uint64(0)) && float64(uint64(value)) == value {
			return uint64(value), true
		}
	}
	return 0, false
}

func agentPeerSummary(summary map[string]any) map[string]any {
	activeSessionID, ok := summary["activeSessionId"].(string)
	if !ok {
		activeSessionID = summaryStringOr(summary, "id", "")
	}
	peer := map[string]any{
		"activeSessionId":       activeSessionID,
		"sessionId":             summaryStringOr(summary, "sessionId", ""),
		"runtimeKind":           summaryStringOr(summary, "runtimeKind", "top-level"),
		"cwd":                   summaryStringOr(summary, "cwd", ""),
		"isStreaming":           boolValue(summary["isStreaming"]),
		"unfinishedActionCount": uint64(0),
	}
	if count, ok := summaryUint64(summary, "unfinishedActionCount"); ok {
		peer["unfinishedActionCount"] = count
	}
	if name := summaryStringValue(summary["sessionName"]); name != nil {
		peer["sessionName"] = name
	}
	for _, key := range []string{
		"parentActiveSessionId", "parentSessionId", "parentSessionPath", "progressNote",
		"toolUseCount", "workerInstanceId", "rosterDeltaSequence",
	} {
		if value, ok := summary[key]; ok && value != nil {
			peer[key] = value
		}
	}
	if file := summaryStringValue(summary["sessionFile"]); file != nil {
		peer["sessionPath"] = file
	}
	if depth, ok := summaryUint64(summary, "rlmDepth"); ok {
		peer["rlmDepth"] = depth
	}
	if status := summaryStringValue(summary["rosterStatus"]); status != nil {
		peer["status"] = status
	} else {
		peer["status"] = "idle"
	}
	if childID := summaryStringValue(summary["rlmChildId"]); childID != nil {
		peer["rlmChildId"] = childID
	}
	return peer
}

func summaryStringOr(summary map[string]any, key, fallback string) string {
	if value, ok := summary[key].(string); ok {
		return value
	}
	return fallback
}

func summaryStringValue(value any) any {
	if text, ok := value.(string); ok {
		return text
	}
	return nil
}

type contextHealthQuery struct {
	caller           *FamilyIdentity
	minToolPercent   *float64
	minActiveSeconds *uint64
	nowMS            uint64
}

func (query contextHealthQuery) project(summary map[string]any) map[string]any {
	activeSessionID, ok := summary["activeSessionId"].(string)
	if !ok {
		return nil
	}
	health, _ := summary["contextHealth"].(map[string]any)
	model, _ := summary["model"].(map[string]any)
	window, windowKnown := summaryUint64(model, "contextWindow")
	if window == 0 {
		windowKnown = false
	}
	tokens, tokensKnown := summaryUint64(health, "toolOutputTokens")
	var percent *float64
	if tokensKnown && windowKnown {
		value := 100 * float64(tokens) / float64(window)
		percent = &value
	}
	activeMS, activeKnown := summaryUint64(health, "activeMsSinceCompaction")
	var seconds *uint64
	if activeKnown {
		var ongoing uint64
		if start, ok := summaryUint64(health, "accruingAsOfMs"); ok && query.nowMS > start {
			ongoing = query.nowMS - start
		}
		if ^uint64(0)-activeMS < ongoing {
			activeMS = ^uint64(0)
		} else {
			activeMS += ongoing
		}
		value := activeMS / 1000
		seconds = &value
	}
	if query.minToolPercent != nil || query.minActiveSeconds != nil {
		meetsTool := percent != nil && query.minToolPercent != nil && *percent >= *query.minToolPercent
		meetsAge := seconds != nil && query.minActiveSeconds != nil && *seconds >= *query.minActiveSeconds
		if !meetsTool && !meetsAge {
			return nil
		}
	}
	var relationship any
	if query.caller != nil {
		if value := query.caller.relationshipToRow(summary); value != "" {
			relationship = value
		}
	}
	return map[string]any{
		"activeSessionId":              activeSessionID,
		"sessionId":                    summaryStringValue(summary["sessionId"]),
		"sessionName":                  summaryStringValue(summary["sessionName"]),
		"parentActiveSessionId":        summaryStringValue(summary["parentActiveSessionId"]),
		"relationship":                 relationship,
		"isStreaming":                  boolValue(summary["isStreaming"]),
		"isCompacting":                 boolValue(summary["isCompacting"]),
		"toolOutputTokens":             optionalUint64Value(tokens, tokensKnown),
		"contextWindow":                optionalUint64Value(window, windowKnown),
		"toolOutputPercent":            percent,
		"lastReleaseKind":              summaryStringValue(health["lastReleaseKind"]),
		"toolResultsSinceRelease":      optionalUint64FromSummary(health, "toolResultsSinceRelease"),
		"activeSecondsSinceCompaction": seconds,
		"compactionEpoch":              summaryStringValue(health["compactionEpoch"]),
	}
}

func boolValue(value any) bool {
	boolean, _ := value.(bool)
	return boolean
}

func optionalUint64Value(value uint64, present bool) any {
	if !present {
		return nil
	}
	return value
}

func optionalUint64FromSummary(summary map[string]any, key string) any {
	value, ok := summaryUint64(summary, key)
	return optionalUint64Value(value, ok)
}

type savedSessionDeleteCapture struct {
	child         bool
	canonicalPath string
	usage         *SessionUsageSummary
	usageByModel  []ModelUsageSummary
}

func captureSavedSessionDelete(path string, knownRuntimeKind *string) savedSessionDeleteCapture {
	fileInfo, statErr := os.Stat(path)
	regular := statErr == nil && fileInfo.Mode().IsRegular()
	info, infoFound := SessionInfo{}, false
	if regular {
		info, infoFound = ReadSessionInfo(path)
	}
	knownChild := knownRuntimeKind != nil && *knownRuntimeKind == "subagent" ||
		infoFound && (info.ParentSessionPath != nil || info.RLMDepth > 0)
	if !knownChild && (knownRuntimeKind != nil || infoFound) {
		return savedSessionDeleteCapture{}
	}
	capture := savedSessionDeleteCapture{child: true, canonicalPath: CanonicalSessionPath(path)}
	if regular {
		capture.usage = readOwnUsageSummary(path)
		if capture.usage != nil {
			capture.usageByModel, _ = OwnUsageByModelOf(path, *capture.usage)
		}
	}
	return capture
}

func tombstoneSavedSessionDeleteCaptured(ledger *RlmSpawnLedger, capture savedSessionDeleteCapture) (int, error) {
	if !capture.child {
		return 0, nil
	}
	captured, err := ledger.TombstoneChildPathWithUsage(capture.canonicalPath, "user", capture.usage, capture.usageByModel)
	if err != nil {
		return 0, err
	}
	if capture.usage == nil {
		return 0, nil
	}
	return captured, nil
}

// RemoveSessionArtifacts removes the durable per-session job-artifact partition.
func RemoveSessionArtifacts(sessionPath string) {
	stem := strings.TrimSuffix(filepath.Base(sessionPath), filepath.Ext(sessionPath))
	if stem == "" {
		return
	}
	dir, ok := SessionArtifactDir(sessionPath, stem)
	if ok {
		_ = os.RemoveAll(dir)
	}
}
