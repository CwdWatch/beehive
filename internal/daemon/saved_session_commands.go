package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/csmoke66/beehive/internal/core"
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
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		return SavedDeleteResult{Error: err.Error()}
	}
	id := core.SessionIDFromRef(path)
	if _, err := transcripts.Header(context.Background(), id); err != nil {
		if errors.Is(err, core.ErrNoTranscript) {
			err = &os.PathError{Op: "remove", Path: path, Err: syscall.ENOENT}
		}
		return SavedDeleteResult{Error: err.Error()}
	}
	if err := transcripts.Delete(context.Background(), id); err != nil {
		return SavedDeleteResult{Error: err.Error()}
	}
	if afterRemoved != nil {
		afterRemoved(path)
	}
	RemoveSessionArtifacts(path)
	return SavedDeleteResult{OK: true, Method: "delete"}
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

func (s *Supervisor) familyRows() []familyRow {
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
	return rows
}

// Check just sibling session_info entries via the (session_id, type, seq) index.
// Rebuilding roster summaries here would read every message while holding the name.
func checkSavedSessionName(store *core.Transcripts, scope NameScope) error {
	var parent *string
	if scope.ParentSessionPath != nil {
		id := core.SessionIDFromRef(*scope.ParentSessionPath)
		parent = &id
	}
	d := store.Database()
	artifacts := filepath.Join(filepath.Dir(d.Path), "session-artifacts") + string(filepath.Separator)
	rows, err := d.QueryContext(context.Background(), `
		SELECT s.id, s.header, e.line FROM sessions s
		CROSS JOIN session_entries e INDEXED BY session_entries_type ON e.session_id = s.id AND e.type = 'session_info'
		LEFT JOIN session_dirs d ON d.session_id = s.id
		WHERE s.parent_id IS ? AND s.id <> ?
		AND (s.parent_id IS NOT NULL OR COALESCE(substr(d.session_dir, 1, length(?)), '') <> ?)
		ORDER BY s.id, e.seq`, parent, scope.ID, artifacts, artifacts)
	if err != nil {
		return err
	}
	defer rows.Close()
	var acc sessionInfoAccumulator
	var previous string
	for rows.Next() {
		var id, header, line string
		if err := rows.Scan(&id, &header, &line); err != nil {
			return err
		}
		if id != previous {
			if acc.info.Name != nil && *acc.info.Name == scope.Name {
				return errors.New(NameUnavailableError(scope.Name, scope.Depth))
			}
			previous = id
			acc = sessionInfoAccumulator{}
			foldSessionInfoLine(&acc, []byte(header))
		}
		if acc.info.ID != "" && acc.info.RLMDepth == scope.Depth {
			foldSessionInfoLine(&acc, []byte(line))
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if acc.info.Name != nil && *acc.info.Name == scope.Name {
		return errors.New(NameUnavailableError(scope.Name, scope.Depth))
	}
	return nil
}

func (s *Supervisor) assertFamilyNameAvailable(scope NameScope) error {
	for _, row := range s.familyRows() {
		if row.id == scope.ID || row.name != scope.Name {
			continue
		}
		if row.depth == scope.Depth && sameNameParent(row, scope) {
			return errors.New(NameUnavailableError(scope.Name, scope.Depth))
		}
	}
	store, err := core.TranscriptsForHome(s.options.AgentDir)
	if err != nil {
		return err
	}
	return checkSavedSessionName(store, scope)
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
	header, ok := ReadSessionHeader(sessionPath)
	if !ok {
		return NameScope{}, fmt.Errorf("Session not found: %s", sessionPath)
	}
	scope := NameScope{ID: header.ID, Name: name, ParentSessionPath: header.ParentSession}
	if header.RLMDepth != nil {
		scope.Depth = uint32(*header.RLMDepth)
	}
	return scope, nil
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
		"parentActiveSessionId", "parentSessionId", "parentSessionPath", "progressNote", "hasBackgroundBash",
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
	info, infoFound := ReadSessionInfo(path)
	knownChild := knownRuntimeKind != nil && *knownRuntimeKind == "subagent" ||
		infoFound && (info.ParentSessionPath != nil || info.RLMDepth > 0)
	if !knownChild && (knownRuntimeKind != nil || infoFound) {
		return savedSessionDeleteCapture{}
	}
	capture := savedSessionDeleteCapture{child: true, canonicalPath: CanonicalSessionPath(path)}
	if infoFound {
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
	if dir := core.SessionArtifactDirForLog(sessionPath); dir != nil {
		_ = os.RemoveAll(*dir)
	}
}
