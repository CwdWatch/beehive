package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// SavedSessionSummary builds the inactive-session summary exposed by list --all.
func SavedSessionSummary(info SessionInfo) map[string]any {
	lifecycle := "draft"
	if info.State != nil && (*info.State == "archived" || *info.State == "crash") {
		lifecycle = "archived"
	} else if info.MessageCount > 0 {
		lifecycle = "live"
	}
	row := map[string]any{"id": info.ID, "lifecycle": lifecycle, "activity": "idle", "isSessionActive": false, "activeSessionId": info.ID, "sessionId": info.ID, "sessionFile": info.Path, "sessionName": info.Name, "cwd": info.Cwd, "isStreaming": false, "isCompacting": false, "attachedClients": 0, "messageCount": info.MessageCount, "sessionActions": map[string]any{"queuedCount": 0, "steering": []any{}, "followUps": []any{}}, "created": info.Created, "modified": info.Modified, "firstMessage": info.FirstMessage, "rlmDepth": info.RLMDepth}
	if info.ParentSessionPath != nil {
		row["parentSessionPath"] = *info.ParentSessionPath
	}
	if info.ThinkingLevel != nil {
		row["thinkingLevel"] = *info.ThinkingLevel
	}
	if info.Usage != nil {
		row["usage"] = info.Usage
	}
	return row
}

type savedSessionSummaryJSON map[string]any

func (row savedSessionSummaryJSON) MarshalJSON() ([]byte, error) {
	fields := make(map[string]any, len(row))
	for key, value := range row {
		fields[key] = value
	}
	if actions, ok := fields["sessionActions"].(map[string]any); ok {
		ordered, err := orderedSessionFields(actions, []string{"queuedCount", "steering", "followUps"})
		if err != nil {
			return nil, err
		}
		fields["sessionActions"] = ordered
	}
	object, err := orderedSessionFields(fields, []string{"id", "lifecycle", "activity", "isSessionActive", "activeSessionId", "sessionId", "sessionFile", "sessionName", "cwd", "isStreaming", "isCompacting", "attachedClients", "messageCount", "sessionActions", "created", "modified", "firstMessage", "rlmDepth", "parentSessionPath", "thinkingLevel", "usage"})
	if err != nil {
		return nil, err
	}
	return marshalProtocolValue(object)
}

// OfflineSessionSummary is the recovering-row fallback for an unreachable worker.
func OfflineSessionSummary(workerID string) json.RawMessage {
	id, _ := json.Marshal(workerID)
	return json.RawMessage(`{"id":` + string(id) + `,"lifecycle":"recovering","activity":"idle","isSessionActive":false,"sessionId":"","cwd":"","isStreaming":false,"isCompacting":false,"attachedClients":0,"messageCount":0,"sessionActions":{"queuedCount":0,"steering":[],"followUps":[]}}`)
}

// savedSessionRowJSON preserves catalog key order without changing map access.
type savedSessionRowJSON map[string]any

func orderedSessionFields(fields map[string]any, keys []string) (types.OrderedObject, error) {
	object := types.NewOrderedObject()
	remaining := make(map[string]any, len(fields))
	for key, value := range fields {
		remaining[key] = value
	}
	for _, key := range keys {
		value, ok := remaining[key]
		if !ok {
			continue
		}
		raw, err := marshalProtocolValue(value)
		if err != nil {
			return object, err
		}
		object.Set(key, raw)
		delete(remaining, key)
	}
	extra := make([]string, 0, len(remaining))
	for key := range remaining {
		extra = append(extra, key)
	}
	sort.Strings(extra)
	for _, key := range extra {
		raw, err := json.Marshal(remaining[key])
		if err != nil {
			return object, err
		}
		object.Set(key, raw)
	}
	return object, nil
}

func (row savedSessionRowJSON) MarshalJSON() ([]byte, error) {
	if row == nil {
		return []byte("null"), nil
	}
	fields := make(map[string]any, len(row))
	for key, value := range row {
		fields[key] = value
	}
	if model, ok := fields["model"].(map[string]any); ok && model != nil {
		ordered, err := orderedSessionFields(model, []string{"provider", "modelId"})
		if err != nil {
			return nil, err
		}
		fields["model"] = ordered
	}
	object, err := orderedSessionFields(fields, []string{"path", "id", "cwd", "rlmDepth", "created", "modified", "messageCount", "firstMessage", "state", "name", "parentSessionPath", "model", "usage", "deletedDescendantUsage", "thinkingLevel", "persistentShells", "factorySpecs"})
	if err != nil {
		return nil, err
	}
	return json.Marshal(object)
}

// SavedSessionRow builds the catalog row for a scanned session.
func SavedSessionRow(info SessionInfo, persistentShells map[string][]any, factorySpecs map[string]int) map[string]any {
	row := map[string]any{"path": info.Path, "id": info.ID, "cwd": info.Cwd, "rlmDepth": info.RLMDepth, "created": info.Created, "modified": info.Modified, "messageCount": info.MessageCount, "firstMessage": info.FirstMessage, "state": nil}
	if info.State != nil {
		row["state"] = map[string]any{"status": *info.State}
	}
	if info.Name != nil {
		row["name"] = *info.Name
	}
	if info.ParentSessionPath != nil {
		row["parentSessionPath"] = *info.ParentSessionPath
	}
	if info.Model != nil {
		row["model"] = map[string]any{"provider": info.Model[0], "modelId": info.Model[1]}
	}
	if info.Usage != nil {
		row["usage"] = info.Usage
	}
	if info.DeletedDescendantUsage != nil {
		row["deletedDescendantUsage"] = info.DeletedDescendantUsage
	}
	if info.ThinkingLevel != nil {
		row["thinkingLevel"] = *info.ThinkingLevel
	}
	if shells, ok := persistentShells[info.ID]; ok {
		row["persistentShells"] = shells
	}
	if count, ok := factorySpecs[info.ID]; ok {
		row["factorySpecs"] = count
	}
	return row
}

// CountFactorySpecs reads the durable factory-entry count for a saved session.
func CountFactorySpecs(info SessionInfo) (int, error) {
	home, err := AgentDir()
	if err != nil {
		return 0, err
	}
	return countFactorySpecsForHome(home, info)
}

func countFactorySpecsForHome(home string, info SessionInfo) (int, error) {
	dir := core.SessionArtifactDirForHome(home, info.ID)
	if dir == nil {
		return 0, nil
	}
	return StoredFactorySpecCount(*dir)
}

// StoredFactorySpecCount reads the local harness factory entries for a saved session.
func StoredFactorySpecCount(sessionArtifactDir string) (int, error) {
	localHarnessDir := core.GetLocalHarnessStateDir(sessionArtifactDir)
	state := core.LoadHarnessState(localHarnessDir, core.HarnessScopeLocal)
	return len(state.Entries[core.RefinementKindFactory]), nil
}

// StoredFactorySpecs collects factory counts off the serving path for one catalog page.
func StoredFactorySpecs(infos []SessionInfo) (map[string]int, error) {
	result := make(map[string]int)
	for _, info := range infos {
		count, err := CountFactorySpecs(info)
		if err != nil {
			return nil, fmt.Errorf("read saved-session factory specs: %w", err)
		}
		if count > 0 {
			result[info.ID] = count
		}
	}
	return result, nil
}

func (s *Supervisor) liveSessionFiles() map[string]struct{} {
	files := make(map[string]struct{})
	for _, file := range s.registry.SessionFiles() {
		files[CanonicalSessionPath(file)] = struct{}{}
	}
	return files
}

// SessionListItemFrame creates one streamed saved-session catalog item.
func SessionListItemFrame(commandID string, row any, activeSessionID *string) map[string]any {
	if fields, ok := row.(map[string]any); ok {
		row = savedSessionRowJSON(fields)
	}
	frame := map[string]any{"id": commandID, "type": "session_list_item", "command": "list_saved_sessions", "session": row}
	if activeSessionID != nil {
		frame["activeSessionId"] = *activeSessionID
	}
	return frame
}

// SessionListProgressFrame reports the number of directory entries walked.
func SessionListProgressFrame(commandID string, loaded, total int, activeSessionID *string) map[string]any {
	frame := map[string]any{"id": commandID, "type": "session_list_progress", "command": "list_saved_sessions", "loaded": loaded, "total": total}
	if activeSessionID != nil {
		frame["activeSessionId"] = *activeSessionID
	}
	return frame
}

// SessionNameReservation holds a subagent name during its admission.
type SessionNameReservation struct {
	supervisor *Supervisor
	key        string
	once       sync.Once
}

// Release frees a reservation. It is safe to call more than once.
func (r *SessionNameReservation) Release() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.supervisor.mu.Lock()
		delete(r.supervisor.pendingSessionNames, r.key)
		r.supervisor.mu.Unlock()
	})
}

// ReserveSubagentCreateName reserves a create's scoped name when it declares a subagent runtime.
// A nil reservation means this create does not participate in sibling-name admission.
func (s *Supervisor) ReserveSubagentCreateName(command DaemonCommand) (*SessionNameReservation, error) {
	if command.Type != "create" {
		return nil, nil
	}
	var payload struct {
		Name            *string                    `json:"name"`
		RuntimeMetadata map[string]json.RawMessage `json:"runtimeMetadata"`
	}
	if err := json.Unmarshal(command.Payload, &payload); err != nil {
		return nil, fmt.Errorf("decode create name: %w", err)
	}
	if payload.Name == nil {
		return nil, nil
	}
	raw, ok := payload.RuntimeMetadata["kind"]
	if !ok {
		return nil, nil
	}
	var kind string
	if json.Unmarshal(raw, &kind) != nil || kind != "subagent" {
		return nil, nil
	}
	var metadata struct {
		Depth      *uint32 `json:"rlmDepth"`
		ParentID   *string `json:"parentSessionId"`
		ParentFile *string `json:"parentSessionFile"`
	}
	metadataJSON, err := json.Marshal(payload.RuntimeMetadata)
	if err != nil {
		return nil, fmt.Errorf("encode create runtime metadata: %w", err)
	}
	if err := json.Unmarshal(metadataJSON, &metadata); err != nil {
		return nil, fmt.Errorf("decode create runtime metadata: %w", err)
	}
	depth := uint32(1)
	if metadata.Depth != nil {
		depth = *metadata.Depth
	}
	scope := NameScope{Name: *payload.Name, Depth: depth, ParentSessionID: metadata.ParentID, ParentSessionPath: metadata.ParentFile}
	key := ReservationKey(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.pendingSessionNames[key]; exists {
		return nil, fmt.Errorf("%s", NameUnavailableError(*payload.Name, scope.Depth))
	}
	s.pendingSessionNames[key] = struct{}{}
	return &SessionNameReservation{supervisor: s, key: key}, nil
}

// SavedSessionListResult is the authoritative terminal response data for a catalog scan.
type SavedSessionListResult struct {
	Sessions   []map[string]any `json:"sessions"`
	Remaining  int              `json:"remaining"`
	NextCursor *string          `json:"nextCursor,omitempty"`
}

func (result SavedSessionListResult) MarshalJSON() ([]byte, error) {
	var rows []savedSessionRowJSON
	if result.Sessions != nil {
		rows = make([]savedSessionRowJSON, len(result.Sessions))
	}
	for i, row := range result.Sessions {
		rows[i] = savedSessionRowJSON(row)
	}
	return json.Marshal(struct {
		Sessions   []savedSessionRowJSON `json:"sessions"`
		Remaining  int                   `json:"remaining"`
		NextCursor *string               `json:"nextCursor,omitempty"`
	}{rows, result.Remaining, result.NextCursor})
}

// ScanSavedSessions scans a stable saved-session page, emitting item/progress frames as rows
// are read. A false emit result stops the scan when the client stream has closed.
func ScanSavedSessions(dir string, cursor *string, limit *int, scopeCWD *string, commandID string, activeSessionID *string, emit func(map[string]any) bool) (SavedSessionListResult, error) {
	return scanSavedSessions(dir, cursor, limit, scopeCWD, commandID, activeSessionID, nil /*factoryEnabled*/, false, emit)
}

// ScanSavedSessionsForAgent adds the live persistent-shell ledger to saved catalog rows.
func ScanSavedSessionsForAgent(dir, agentDir string, cursor *string, limit *int, scopeCWD *string, commandID string, activeSessionID *string, emit func(map[string]any) bool) (SavedSessionListResult, error) {
	return scanSavedSessions(agentDir, cursor, limit, scopeCWD, commandID, activeSessionID, LivePersistentShellRowsBySession(agentDir), core.FactoryEnabled(agentDir), emit)
}

func scanSavedSessions(dir string, cursor *string, limit *int, scopeCWD *string, commandID string, activeSessionID *string, persistentShells map[string][]any, factoryEnabled bool, emit func(map[string]any) bool) (SavedSessionListResult, error) {
	factorySpecs := make(map[string]int)
	var result SavedSessionListResult
	var scanErr error
	fileTotal := 0
	page := listSessionsWith(dir, cursor, limit, func(index, total int, info SessionInfo) bool {
		fileTotal = total
		if scopeCWD != nil && info.Cwd != *scopeCWD {
			return true
		}
		if factoryEnabled {
			count, err := countFactorySpecsForHome(dir, info)
			if err != nil {
				scanErr = err
				return false
			}
			if count > 0 {
				factorySpecs[info.ID] = count
			}
		}
		row := SavedSessionRow(info, persistentShells, factorySpecs)
		if emit != nil && !emit(SessionListItemFrame(commandID, row, activeSessionID)) {
			return false
		}
		if emit != nil && !emit(SessionListProgressFrame(commandID, index+1, total, activeSessionID)) {
			return false
		}
		return true
	})
	if scanErr != nil {
		return result, scanErr
	}
	result.Remaining = page.Remaining
	result.NextCursor = page.NextCursor
	for _, info := range page.Infos {
		if scopeCWD == nil || info.Cwd == *scopeCWD {
			result.Sessions = append(result.Sessions, SavedSessionRow(info, persistentShells, factorySpecs))
		}
	}
	if result.Sessions == nil {
		result.Sessions = []map[string]any{}
	}
	if emit != nil && fileTotal > 0 {
		_ = emit(SessionListProgressFrame(commandID, fileTotal, fileTotal, activeSessionID))
	}
	return result, nil
}

// HandleList answers the live-worker list or merges the saved catalog with live residents.
func (s *Supervisor) HandleList(ctx context.Context, commandID, typeName string, all *bool, cwd, sessionDir *string) DaemonResponse {
	_, err := sessionListDirectory(sessionDir, s.options.AgentDir)
	if err != nil {
		return sessionListFailure(commandID, typeName, err.Error())
	}
	summaries := make([]any, 0)
	if all == nil || !*all {
		summaries = s.workerSummaries(ctx, s.registry.List())
	} else {
		infos := listSessions(s.options.AgentDir)
		if cwd != nil {
			filtered := infos[:0]
			for _, info := range infos {
				if info.Cwd == *cwd {
					filtered = append(filtered, info)
				}
			}
			infos = filtered
		}
		residents := s.registry.List()
		files := make([]string, len(residents))
		for i, resident := range residents {
			files[i] = resident.DescriptorSnapshot().SessionFile
		}
		live := s.workerSummaries(ctx, residents)
		used := make([]bool, len(residents))
		for _, info := range infos {
			if cwd != nil && info.Cwd != *cwd {
				continue
			}
			canonical := CanonicalSessionFileString(info.Path)
			found := -1
			for i, file := range files {
				if !used[i] && file != "" && CanonicalSessionFileString(file) == canonical {
					found = i
					break
				}
			}
			if found >= 0 {
				used[found] = true
				summaries = append(summaries, live[found])
			} else {
				summaries = append(summaries, savedSessionSummaryJSON(SavedSessionSummary(info)))
			}
		}
		ledger, ledgerErr := s.rlmSpawnLedgerFor(sessionDir)
		if ledgerErr != nil {
			return sessionListFailure(commandID, typeName, ledgerErr.Error())
		}
		edges, _, edgeErr := ledger.EdgesWithDeletedChildren()
		if edgeErr != nil {
			return sessionListFailure(commandID, typeName, fmt.Sprintf("Could not walk passive RLM children: %v", edgeErr))
		}
		{
			known := make(map[string]struct{})
			parentIDs := make(map[string]string)
			activeFiles := make(map[string]struct{})
			for _, info := range infos {
				known[CanonicalSessionFileString(info.Path)] = struct{}{}
			}
			for i, resident := range residents {
				file := files[i]
				if file != "" {
					key := CanonicalSessionFileString(file)
					known[key] = struct{}{}
					parentIDs[key] = resident.WorkerID
					activeFiles[key] = struct{}{}
				}
			}
			emitted := make(map[string]struct{})
			metadataCache := make(map[string][]LegacyRLMSubagentEntry)
			for pass := 0; pass < len(edges); pass++ {
				changed := false
				for _, edge := range edges {
					parent := CanonicalSessionFileString(edge.Parent)
					child := CanonicalSessionFileString(edge.Child)
					if _, ok := known[parent]; !ok {
						continue
					}
					if _, ok := known[child]; ok {
						continue
					}
					known[child] = struct{}{}
					changed = true
					if _, active := activeFiles[child]; active {
						continue
					}
					info, ok := ReadSessionInfo(edge.Child)
					if !ok || (cwd != nil && info.Cwd != *cwd) {
						continue
					}
					if _, dup := emitted[child]; dup {
						continue
					}
					parentID := parentIDs[parent]
					var activeID *string
					if parentID != "" {
						activeID = &parentID
					}
					edgeView := RLMChildLedgerEdge{ChildID: edge.ChildID, Parent: edge.Parent, Child: edge.Child, Depth: edge.Depth, Name: edge.Name}
					row := PassiveChildSummary(PassiveRLMChild{Edge: edgeView, Info: sessionInfoMap(info), Metadata: RLMChildMetadataForEdge(s.options.AgentDir, edgeView, metadataCache), ParentActiveSessionID: activeID})
					summaries = append(summaries, row)
					emitted[child] = struct{}{}
				}
				if !changed {
					break
				}
			}
		}
		for i, summary := range live {
			if !used[i] {
				summaries = append(summaries, summary)
			}
		}
	}
	return DaemonResponse{Type: typeName, ID: &commandID, Success: true, Data: map[string]any{"sessions": summaries}}
}

func sessionInfoMap(info SessionInfo) map[string]any {
	row := map[string]any{"path": info.Path, "id": info.ID, "cwd": info.Cwd, "rlmDepth": info.RLMDepth, "created": info.Created, "modified": info.Modified, "messageCount": info.MessageCount, "firstMessage": info.FirstMessage}
	if info.Name != nil {
		row["name"] = *info.Name
	}
	if info.State != nil {
		row["state"] = *info.State
	}
	if info.ThinkingLevel != nil {
		row["thinkingLevel"] = *info.ThinkingLevel
	}
	if info.Usage != nil {
		row["usage"] = info.Usage
	}
	if info.ParentSessionPath != nil {
		row["parentSessionPath"] = *info.ParentSessionPath
	}
	return row
}

// HandleCreate runs the serialized create/reuse admission and returns the live session summary.
func (s *Supervisor) HandleCreate(ctx context.Context, command DaemonCommand, clientID string, reuse ReuseOperations) (json.RawMessage, error) {
	opening, err := s.OpeningGuardForCreate(ctx, command)
	if err != nil {
		return nil, err
	}
	if opening != nil {
		defer opening.Release()
	}
	target, err := CreateTarget(command)
	if err != nil {
		return nil, err
	}
	adopted := ""
	if target != "" {
		adopted, err = s.adoptDescriptorForSessionFile(ctx, target)
		if err != nil {
			return nil, err
		}
	}
	if summary, reused, err := s.ReuseLiveWorkerForCreate(ctx, command, clientID, reuse); err != nil {
		return nil, err
	} else if reused {
		return summary, nil
	}
	if adopted != "" {
		return nil, fmt.Errorf("reopened worker %s is unavailable", adopted)
	}
	reservation, err := s.ReserveSubagentCreateName(command)
	if err != nil {
		return nil, err
	}
	if reservation != nil {
		defer reservation.Release()
	}
	var fields struct {
		Name      *string `json:"name"`
		Lifecycle *string `json:"lifecycle"`
	}
	if err := json.Unmarshal(command.Payload, &fields); err != nil {
		return nil, fmt.Errorf("decode create command: %w", err)
	}
	if fields.Name != nil {
		if err := s.AssertSessionNameAvailable(ctx, *fields.Name); err != nil {
			return nil, err
		}
	}
	var ownerClientID *string
	if fields.Lifecycle != nil && *fields.Lifecycle == string(types.DaemonSessionLifecycleClientOwned) {
		ownerClientID = &clientID
	}
	resident, created, err := s.launchWorker(ctx, &command, ownerClientID, RosterFamilySeedCreate)
	if err != nil {
		return nil, err
	}
	if err := s.recordRlmChildAdmission(ctx, command, created); err != nil {
		_ = s.stopWorker(ctx, resident)
		return nil, err
	}
	response, err := s.routeCommandTyped(ctx, resident, "get_state", json.RawMessage(`{}`), time.Duration(RouteTimeoutMS)*time.Millisecond, SupervisorInternal)
	summary := created
	if err == nil && response.Success && response.Data != nil {
		if encoded, e := json.Marshal(response.Data); e == nil {
			summary = encoded
		}
	}
	s.writeRosterSummaryForResident(ctx, resident, summary)
	var finalSummary map[string]json.RawMessage
	if json.Unmarshal(summary, &finalSummary) == nil {
		var root string
		if raw := finalSummary["sessionFile"]; raw != nil {
			_ = json.Unmarshal(raw, &root)
		}
		if root == "" {
			_ = json.Unmarshal(created, &finalSummary)
			_ = json.Unmarshal(finalSummary["sessionFile"], &root)
		}
		if root != "" {
			s.SpawnRosterRegistrationSeed(ctx, root)
		}
	}
	return summary, nil
}

func (s *Supervisor) recordRlmChildAdmission(ctx context.Context, command DaemonCommand, summary json.RawMessage) error {
	if command.Type != "create" {
		return nil
	}
	var payload struct {
		Name            *string                    `json:"name"`
		Config          map[string]json.RawMessage `json:"config"`
		RuntimeMetadata map[string]json.RawMessage `json:"runtimeMetadata"`
	}
	if err := json.Unmarshal(command.Payload, &payload); err != nil {
		return fmt.Errorf("decode RLM child admission: %w", err)
	}
	var kind string
	_ = json.Unmarshal(payload.RuntimeMetadata["kind"], &kind)
	if kind != "subagent" {
		return nil
	}
	var childID, parent string
	if err := json.Unmarshal(payload.RuntimeMetadata["rlmChildId"], &childID); err != nil || childID == "" {
		return fmt.Errorf("RLM child admission is missing rlmChildId")
	}
	if err := json.Unmarshal(payload.RuntimeMetadata["parentSessionFile"], &parent); err != nil || parent == "" {
		return fmt.Errorf("RLM child admission is missing parentSessionFile")
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(summary, &result); err != nil {
		return fmt.Errorf("decode created child summary: %w", err)
	}
	var child, name string
	_ = json.Unmarshal(result["sessionFile"], &child)
	_ = json.Unmarshal(result["sessionName"], &name)
	if child == "" {
		return fmt.Errorf("RLM child admission is missing the child session file")
	}
	if name == "" && payload.Name != nil {
		name = *payload.Name
	}
	var depth uint32 = 1
	if raw := payload.RuntimeMetadata["rlmDepth"]; raw != nil {
		_ = json.Unmarshal(raw, &depth)
	}
	sessionDir := filepath.Dir(child)
	if raw := payload.Config["sessionDir"]; raw != nil {
		_ = json.Unmarshal(raw, &sessionDir)
	}
	ledger, err := s.rlmSpawnLedgerFor(nil)
	if err != nil {
		return err
	}
	var factory *RlmFactoryTag
	if raw := payload.RuntimeMetadata["factory"]; len(raw) > 0 {
		var fields struct {
			RunID   *string `json:"runId"`
			SpecID  *string `json:"specId"`
			StateID *string `json:"stateId"`
		}
		if json.Unmarshal(raw, &fields) == nil && fields.RunID != nil && fields.SpecID != nil && fields.StateID != nil {
			factory = &RlmFactoryTag{RunID: *fields.RunID, SpecID: *fields.SpecID, StateID: *fields.StateID}
		}
	}
	if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: childID, Parent: parent, Child: child, Depth: depth, Name: name, Factory: factory}); err != nil {
		return fmt.Errorf("append RLM ledger spawn: %w", err)
	}
	display := RLMSubagentDisplayEntry{Type: "rlm_subagent", ChildID: childID, SessionName: name, SessionDir: sessionDir, SessionFile: child, Status: "running", CreatedAt: NowMillis()}
	_ = json.Unmarshal(payload.RuntimeMetadata["rlmParentNodeId"], &display.RLMParentNodeID)
	_ = json.Unmarshal(payload.RuntimeMetadata["prompt"], &display.Prompt)
	_ = json.Unmarshal(payload.RuntimeMetadata["spawnCode"], &display.SpawnCode)
	_ = json.Unmarshal(payload.RuntimeMetadata["model"], &display.Model)
	if written, err := WriteRLMSubagentDisplay(s.options.AgentDir, display); err != nil {
		return fmt.Errorf("persist RLM subagent display: %w", err)
	} else if !written {
		s.logLine("skipped RLM subagent display: deleted tombstone exists")
	}
	return nil
}

// AssertSessionNameAvailable rejects blank or currently used root-level names.
func (s *Supervisor) AssertSessionNameAvailable(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("Session name cannot be empty")
	}
	for _, resident := range s.registry.List() {
		summary := s.workerSummary(ctx, resident)
		encoded, err := json.Marshal(summary)
		if err != nil {
			continue
		}
		var value map[string]any
		if json.Unmarshal(encoded, &value) != nil {
			continue
		}
		if value["sessionName"] == name {
			return fmt.Errorf("Agent name %q is unavailable: an agent of that name already exists at depth 0 under this parent", name)
		}
	}
	return nil
}

func (s *Supervisor) sessionBindingTable() *sessionBindingTable { return s.sessionBindings }

// RecordSessionBinding stores a durable session identity and publishes supersedes.
func (s *Supervisor) RecordSessionBinding(active string, sessionID, sessionFile *string) error {
	table := s.sessionBindingTable()
	table.persistMu.Lock()
	defer table.persistMu.Unlock()
	if active == "" || sessionFile == nil || *sessionFile == "" {
		return nil
	}
	file := canonicalBindingPath(*sessionFile)
	var sid *string
	if sessionID != nil && *sessionID != "" {
		sid = sessionID
	}
	if table.database != nil {
		err := table.database.Tx(context.Background(), func(tx *sql.Tx) error {
			if sid != nil {
				if _, err := tx.Exec(`UPDATE supervisor_bindings SET active_id = ? WHERE socket_path = ? AND session_file = ? AND session_id = ?`, active, table.socketPath, file, *sid); err != nil {
					return err
				}
			}
			_, err := tx.Exec(`INSERT INTO supervisor_bindings(socket_path, selector, active_id, session_id, session_file) VALUES (?,?,?,?,?) ON CONFLICT(socket_path, selector) DO UPDATE SET active_id=excluded.active_id, session_id=excluded.session_id, session_file=excluded.session_file`, table.socketPath, active, active, sid, file)
			return err
		})
		if err != nil {
			return fmt.Errorf("persist session binding: %w", err)
		}
	}
	previous, binding, changed := table.record(active, sessionID, sessionFile)
	if !changed {
		return nil
	}
	for _, old := range previous {
		payload, _ := json.Marshal(map[string]any{"type": "session_binding", "previousActiveSessionId": old, "activeSessionId": binding.ActiveSessionID, "sessionId": binding.SessionID, "sessionFile": binding.SessionFile})
		s.subscribers.Publish(old, payload)
	}
	return nil
}

// BindingTarget resolves a stale selector only to its matching connected, ready resident.
func (s *Supervisor) BindingTarget(selector string) *ResidentWorker {
	binding := s.sessionBindingTable().bindingFor(selector)
	if binding == nil || binding.SessionID == nil || binding.SessionFile == nil {
		return nil
	}
	var resident *ResidentWorker
	for _, candidate := range s.registry.ListBySessionFile(*binding.SessionFile) {
		descriptor := candidate.DescriptorSnapshot()
		if (candidate.WorkerID == binding.ActiveSessionID || descriptor.RootActiveSessionID == binding.ActiveSessionID) && descriptor.RootSessionID != nil && *descriptor.RootSessionID == *binding.SessionID {
			resident = candidate
			break
		}
	}
	if resident == nil {
		return nil
	}
	if resident.RouteState().End != WorkerLive {
		return nil
	}
	if !resident.RouteState().Connected || !resident.RouteState().SessionReady {
		return nil
	}
	return resident
}

// RebindConnection retargets a stale selector and notifies clients that were attached to it.
func (s *Supervisor) RebindConnection(selector string, resident *ResidentWorker, attached *ClientSubscriptions) string {
	current := resident.WorkerID
	if !attached.Rebind(s.subscribers, selector, current) {
		return current
	}
	descriptor := resident.DescriptorSnapshot()
	payload, _ := json.Marshal(map[string]any{"type": "session_binding", "previousActiveSessionId": selector, "activeSessionId": current, "sessionId": descriptor.RootSessionID, "sessionFile": descriptor.SessionFile})
	s.subscribers.Publish(current, payload)
	return current
}

// HandleSavedSessionList streams catalog rows and returns the authoritative page.
func (s *Supervisor) HandleSavedSessionList(commandID string, command DaemonCommand, emit func(map[string]any) bool) DaemonResponse {
	var input struct {
		CWD             *string `json:"cwd"`
		SessionDir      *string `json:"sessionDir"`
		ActiveSessionID *string `json:"activeSessionId"`
		Scope           *string `json:"scope"`
		Limit           *int    `json:"limit"`
		Cursor          *string `json:"cursor"`
	}
	if err := json.Unmarshal(command.Payload, &input); err != nil {
		return sessionListFailure(commandID, "list_saved_sessions", err.Error())
	}
	if input.ActiveSessionID != nil && s.registry.Get(*input.ActiveSessionID) == nil {
		message := unknownActiveSession(*input.ActiveSessionID)
		return sessionListFailure(commandID, "list_saved_sessions", message)
	}
	if input.CWD == nil && input.ActiveSessionID == nil {
		return sessionListFailure(commandID, "list_saved_sessions", `The "paths[0]" property must be of type string, got undefined`)
	}
	cwdValue, sessionDirValue, err := s.savedListScope(input.CWD, input.SessionDir, input.ActiveSessionID)
	if err != nil {
		return sessionListFailure(commandID, "list_saved_sessions", err.Error())
	}
	cwd := cwdValue
	dir, err := sessionListDirectory(sessionDirValue, s.options.AgentDir)
	if err != nil {
		return sessionListFailure(commandID, "list_saved_sessions", err.Error())
	}
	var scope *string
	if input.Scope != nil && *input.Scope == "current" {
		scope = &cwd
	}
	result, err := ScanSavedSessionsForAgent(dir, s.options.AgentDir, input.Cursor, input.Limit, scope, commandID, input.ActiveSessionID, emit)
	if err != nil {
		return sessionListFailure(commandID, "list_saved_sessions", err.Error())
	}
	return DaemonResponse{Type: "list_saved_sessions", ID: &commandID, Success: true, Data: result}
}

func (s *Supervisor) savedListScope(cwd, sessionDir, activeSessionID *string) (string, *string, error) {
	if activeSessionID == nil {
		if cwd == nil {
			return "", nil, fmt.Errorf(`The "paths[0]" property must be of type string, got undefined`)
		}
		return *cwd, sessionDir, nil
	}
	resident := s.registry.Get(*activeSessionID)
	if resident == nil {
		return "", nil, fmt.Errorf("%s", unknownActiveSession(*activeSessionID))
	}
	// The descriptor's durable create command is authoritative for session-addressed scope.
	content, err := workerdescriptors.Read(resident.DescriptorPath)
	if err != nil {
		return "", nil, err
	}
	var descriptor struct {
		CreateCommand map[string]json.RawMessage `json:"createCommand"`
	}
	if err := json.Unmarshal(content, &descriptor); err != nil {
		return "", nil, fmt.Errorf("decode worker create scope: %w", err)
	}
	resolvedCWD := "/"
	if raw := descriptor.CreateCommand["cwd"]; raw != nil {
		_ = json.Unmarshal(raw, &resolvedCWD)
	}
	var resolvedDir *string
	if raw := descriptor.CreateCommand["sessionDir"]; raw != nil {
		_ = json.Unmarshal(raw, &resolvedDir)
	}
	return resolvedCWD, resolvedDir, nil
}

func sessionListDirectory(sessionDir *string, agentDir string) (string, error) {
	if sessionDir != nil {
		return ExpandTilde(*sessionDir)
	}
	return SessionsDir(agentDir)
}
func sessionListFailure(commandID, typeName, message string) DaemonResponse {
	return DaemonResponse{Type: typeName, ID: &commandID, Success: false, Error: &message}
}

func (s *Supervisor) workerSummaries(ctx context.Context, residents []*ResidentWorker) []any {
	summaries := make([]any, len(residents))
	var wg sync.WaitGroup
	for i, resident := range residents {
		wg.Add(1)
		go func(index int, worker *ResidentWorker) {
			defer wg.Done()
			summaries[index] = s.workerSummary(ctx, worker)
		}(i, resident)
	}
	wg.Wait()
	return summaries
}

func (s *Supervisor) workerSummary(ctx context.Context, resident *ResidentWorker) any {
	reply, err := s.routeCommand(ctx, resident, "get_state", json.RawMessage(`{}`), time.Duration(SummaryTimeoutMS)*time.Millisecond, SupervisorInternal)
	if err == nil {
		response, decodeErr := reply.TypedResponse()
		if decodeErr == nil && response.Success && response.Data != nil {
			if reply.Relayed != nil {
				var raw struct {
					Data json.RawMessage `json:"data"`
				}
				if json.Unmarshal(reply.Relayed.Payload, &raw) == nil && len(raw.Data) > 0 {
					return raw.Data
				}
			}
			return response.Data
		}
	}
	return OfflineSessionSummary(resident.WorkerID)
}

// adoptDescriptorForSessionFile reopens the persisted worker of a session file, if one exists, so
// the session keeps its active id and its saved queue instead of starting a fresh worker. It
// returns the adopted worker id, or "" when no descriptor belongs to the file.
func (s *Supervisor) adoptDescriptorForSessionFile(ctx context.Context, target string) (string, error) {
	descriptors, err := loadDescriptors(s.descriptorDir, s.options.SocketPath, target)
	if err != nil {
		return "", err
	}
	var newest *persistedWorkerDescriptor
	var newestModified time.Time
	for _, descriptor := range descriptors {
		path := filepath.Join(s.descriptorDir, descriptor.WorkerID+".json")
		file := descriptor.SessionFile
		if _, pendingFile, _, ok := ReadIdentityPending(path); ok {
			file = pendingFile
		}
		if file == "" || CanonicalSessionPath(file) != CanonicalSessionPath(target) || descriptor.StopRequestedAt != nil {
			continue
		}
		modified, err := workerdescriptors.Modified(path)
		if err != nil {
			return "", err
		}
		if newest == nil || modified.After(newestModified) {
			newest = &persistedWorkerDescriptor{Path: path, Descriptor: descriptor}
			newestModified = modified
		}
	}
	if newest != nil {
		outcome := s.adoptPersistedWorkerWithIntent(ctx, newest.Path, newest.Descriptor, adoptionForOpen)
		if outcome != AdoptionAdoptedLive && outcome != AdoptionRevived {
			return "", fmt.Errorf("could not reopen session %q using worker %s", target, newest.Descriptor.WorkerID)
		}
		return newest.Descriptor.WorkerID, nil
	}
	return "", nil
}
