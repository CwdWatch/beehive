package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// isSavedSessionCommand reports whether this command belongs to this routing stage.
func (s *Supervisor) invalidatePassiveCatalog() {
	if s.passiveCatalog != nil {
		s.passiveCatalog.Invalidate()
	}
}

func (s *Supervisor) SpawnPassiveCatalogWarmup(ctx context.Context) {
	if s.passiveCatalog == nil {
		return
	}
	go func() {
		if _, err := s.passiveCatalog.Rows(ctx, false); err != nil && ctx.Err() == nil {
			s.logLine("passive catalog warmup failed: " + err.Error())
		}
	}()
}

func isSavedSessionCommand(commandType string) bool {
	switch commandType {
	case "list", "list_saved_sessions", "search_session_content", "rename_saved_session":
		return true
	default:
		return false
	}
}

// SavedSessionCommand identifies saved-session operations handled by the supervisor.
func SavedSessionCommand(commandType string) bool {
	switch commandType {
	case "list", "list_saved_sessions", "search_session_content", "rename_saved_session", "delete_saved_session":
		return true
	default:
		return false
	}
}

func (s *Supervisor) executeSavedSessionClientCommand(request clientCommandContext) (ClientDispatchResult, bool) {
	id, kind := request.envelope.ID, request.envelope.Type
	fail := func(err error) ClientDispatchResult {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, err.Error())}}
	}
	switch kind {
	case "list":
		var input struct {
			All        *bool   `json:"all"`
			CWD        *string `json:"cwd"`
			SessionDir *string `json:"sessionDir"`
		}
		if err := json.Unmarshal(request.command.Payload, &input); err != nil {
			return fail(err), true
		}
		response := s.HandleList(request.ctx, id, kind, input.All, input.CWD, input.SessionDir)
		return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(response)}}, true
	case "list_saved_sessions":
		var input struct {
			CWD             *string `json:"cwd"`
			SessionDir      *string `json:"sessionDir"`
			ActiveSessionID *string `json:"activeSessionId"`
			Scope           *string `json:"scope"`
			Limit           *int    `json:"limit"`
			Cursor          *string `json:"cursor"`
		}
		if err := json.Unmarshal(request.command.Payload, &input); err != nil {
			return fail(err), true
		}
		frames := make([][]byte, 0)
		response := s.HandleSavedSessionList(id, request.command, func(event map[string]any) bool {
			frame, err := json.Marshal(event)
			if err != nil {
				return false
			}
			frames = append(frames, append(frame, '\n'))
			return true
		})
		frames = append(frames, marshalDaemonResponse(response))
		return ClientDispatchResult{Frames: frames}, true
	case "search_session_content":
		var input struct {
			SessionDir *string `json:"sessionDir"`
			Query      string  `json:"query"`
		}
		if err := json.Unmarshal(request.command.Payload, &input); err != nil {
			return fail(err), true
		}
		dir, err := sessionListDirectory(input.SessionDir, s.options.AgentDir)
		if err != nil {
			return fail(err), true
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(id, kind, true, map[string]any{"sessionIds": searchSessionContent(dir, input.Query)}, "")}}, true
	case "rename_saved_session":
		var input struct {
			SessionPath     string  `json:"sessionPath"`
			Name            string  `json:"name"`
			ActiveSessionID *string `json:"activeSessionId"`
		}
		if err := json.Unmarshal(request.command.Payload, &input); err != nil {
			return fail(err), true
		}
		if input.ActiveSessionID != nil {
			name := strings.TrimSpace(input.Name)
			if name == "" {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, "Session name must not be empty")}}, true
			}
			info, ok := ReadSessionInfo(input.SessionPath)
			if !ok {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, "Saved session not found")}}, true
			}
			scope := NameScope{Name: name, Depth: info.RLMDepth, ParentSessionPath: info.ParentSessionPath}
			key := ReservationKey(scope)
			s.mu.Lock()
			if _, exists := s.pendingSessionNames[key]; exists {
				s.mu.Unlock()
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, NameUnavailableError(name, info.RLMDepth))}}, true
			}
			s.pendingSessionNames[key] = struct{}{}
			s.mu.Unlock()
			reservation := &SessionNameReservation{supervisor: s, key: key}
			defer reservation.Release()
			s.rosterMu.Lock()
			for _, entry := range s.roster.Entries() {
				var sibling struct {
					Name   string  `json:"sessionName"`
					Path   string  `json:"sessionFile"`
					Depth  uint32  `json:"rlmDepth"`
					Parent *string `json:"parentSessionPath"`
				}
				if json.Unmarshal(entry.Summary, &sibling) != nil || sibling.Name != name || sibling.Depth != info.RLMDepth || CanonicalSessionPath(sibling.Path) == CanonicalSessionPath(input.SessionPath) {
					continue
				}
				sameParent := (sibling.Parent == nil && info.ParentSessionPath == nil) || (sibling.Parent != nil && info.ParentSessionPath != nil && CanonicalSessionPath(*sibling.Parent) == CanonicalSessionPath(*info.ParentSessionPath))
				if sameParent {
					s.rosterMu.Unlock()
					return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, NameUnavailableError(name, info.RLMDepth))}}, true
				}
			}
			s.rosterMu.Unlock()
			matches, _ := filepath.Glob(filepath.Join(filepath.Dir(input.SessionPath), "*.jsonl"))
			for _, path := range matches {
				other, valid := ReadSessionInfo(path)
				if !valid || CanonicalSessionPath(path) == CanonicalSessionPath(input.SessionPath) || other.Name == nil || *other.Name != name || other.RLMDepth != info.RLMDepth {
					continue
				}
				sameParent := (other.ParentSessionPath == nil && info.ParentSessionPath == nil) || (other.ParentSessionPath != nil && info.ParentSessionPath != nil && CanonicalSessionPath(*other.ParentSessionPath) == CanonicalSessionPath(*info.ParentSessionPath))
				if sameParent {
					return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, NameUnavailableError(name, info.RLMDepth))}}, true
				}
			}
			worker := s.registry.Get(*input.ActiveSessionID)
			if worker == nil {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, unknownActiveSession(*input.ActiveSessionID))}}, true
			}
			typeName, payload, err := ClientCommandPayload(request.command.Payload, request.clientID)
			if err != nil {
				return fail(err), true
			}
			reply, err := s.RouteCommandReady(request.ctx, worker, typeName, payload, 30*time.Second, ClientRequest)
			if err != nil {
				return fail(err), true
			}
			return ClientDispatchResult{Frames: [][]byte{stampClientResponse(reply.RelayedPayload(), id, kind)}}, true
		}
		name := strings.TrimSpace(input.Name)
		if name == "" {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, "Session name must not be empty")}}, true
		}
		info, ok := ReadSessionInfo(input.SessionPath)
		if !ok {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, "Saved session not found")}}, true
		}
		scope := NameScope{Name: name, Depth: info.RLMDepth, ParentSessionPath: info.ParentSessionPath}
		key := ReservationKey(scope)
		s.mu.Lock()
		if _, exists := s.pendingSessionNames[key]; exists {
			s.mu.Unlock()
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, NameUnavailableError(name, info.RLMDepth))}}, true
		}
		s.pendingSessionNames[key] = struct{}{}
		s.mu.Unlock()
		reservation := &SessionNameReservation{supervisor: s, key: key}
		defer reservation.Release()
		// Check resident as well as catalog siblings in the same RLM family.
		s.rosterMu.Lock()
		for _, entry := range s.roster.Entries() {
			var sibling struct {
				Name   string  `json:"sessionName"`
				Path   string  `json:"sessionFile"`
				Depth  uint32  `json:"rlmDepth"`
				Parent *string `json:"parentSessionPath"`
			}
			if json.Unmarshal(entry.Summary, &sibling) != nil || sibling.Name != name || CanonicalSessionPath(sibling.Path) == CanonicalSessionPath(input.SessionPath) || sibling.Depth != info.RLMDepth {
				continue
			}
			sameParent := (sibling.Parent == nil && info.ParentSessionPath == nil) || (sibling.Parent != nil && info.ParentSessionPath != nil && CanonicalSessionPath(*sibling.Parent) == CanonicalSessionPath(*info.ParentSessionPath))
			if sameParent {
				s.rosterMu.Unlock()
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, NameUnavailableError(name, info.RLMDepth))}}, true
			}
		}
		s.rosterMu.Unlock()
		// Ensure no saved sibling acquired the name since the reservation was made.
		matches, _ := filepath.Glob(filepath.Join(filepath.Dir(input.SessionPath), "*.jsonl"))
		for _, path := range matches {
			other, valid := ReadSessionInfo(path)
			if !valid || CanonicalSessionPath(path) == CanonicalSessionPath(input.SessionPath) || other.Name == nil || *other.Name != name || other.RLMDepth != info.RLMDepth {
				continue
			}
			sameParent := (other.ParentSessionPath == nil && info.ParentSessionPath == nil) || (other.ParentSessionPath != nil && info.ParentSessionPath != nil && CanonicalSessionPath(*other.ParentSessionPath) == CanonicalSessionPath(*info.ParentSessionPath))
			if sameParent {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, NameUnavailableError(name, info.RLMDepth))}}, true
			}
		}
		if err := AppendSavedSessionName(input.SessionPath, name); err != nil {
			return fail(err), true
		}
		ledger, err := s.rlmSpawnLedgerFor(nil)
		if err == nil {
			edges, _, readErr := ledger.Read()
			if readErr == nil {
				for _, edge := range edges {
					if CanonicalSessionPath(edge.Child) == CanonicalSessionPath(input.SessionPath) && !edge.Deleted {
						_ = ledger.AppendRename(edge.ChildID, edge.Child, name)
					}
				}
			}
		}
		s.rosterMu.Lock()
		row := s.roster.BySessionFile(input.SessionPath)
		s.rosterMu.Unlock()
		if row != nil {
			var summary map[string]json.RawMessage
			if json.Unmarshal(row.Summary, &summary) == nil {
				encoded, _ := json.Marshal(name)
				summary["sessionName"] = encoded
				raw, _ := json.Marshal(summary)
				s.rosterMu.Lock()
				changed := s.roster.WriteSummary(raw, row.WorkerID, nil)
				s.rosterMu.Unlock()
				s.PushRosterUpdate([]AgentRosterEntry{changed}, nil)
			}
		}
		s.invalidatePassiveCatalog()
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(id, kind, true, nil, "")}}, true
	case "delete_saved_session":
		if !hasNoActiveSessionSelector(request.command.Payload) {
			return ClientDispatchResult{}, false
		}
		var input struct {
			SessionPath string `json:"sessionPath"`
		}
		if err := json.Unmarshal(request.command.Payload, &input); err != nil {
			return fail(err), true
		}
		if worker := s.registry.FindBySessionFile(input.SessionPath); worker != nil {
			if worker.DescriptorSnapshot().OwnerClientID != nil && *worker.DescriptorSnapshot().OwnerClientID != request.clientID {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, unknownActiveSession(input.SessionPath))}}, true
			}
			typeName, payload, err := ClientCommandPayload(request.command.Payload, request.clientID)
			if err != nil {
				return fail(err), true
			}
			reply, err := s.RouteCommandReady(request.ctx, worker, typeName, payload, 30*time.Second, ClientRequest)
			if err != nil {
				return fail(err), true
			}
			return ClientDispatchResult{Frames: [][]byte{stampClientResponse(reply.RelayedPayload(), id, kind)}}, true
		}
		canonical := CanonicalSessionPath(input.SessionPath)
		s.rosterMu.Lock()
		row := s.roster.BySessionFile(input.SessionPath)
		s.rosterMu.Unlock()
		var deleteUsage *SessionUsageSummary
		var deleteByModel []ModelUsageSummary
		childSession, infoFound, runtimeKindKnown := false, false, false
		if info, ok := ReadSessionInfo(input.SessionPath); ok {
			infoFound = true
			childSession = info.ParentSessionPath != nil || info.RLMDepth > 0
			if childSession && info.Usage != nil {
				copy := *info.Usage
				deleteUsage = &copy
				deleteByModel, _ = OwnUsageByModelOf(input.SessionPath, *info.Usage)
			}
		}
		if row != nil {
			var runtime struct {
				Kind *string `json:"runtimeKind"`
			}
			if json.Unmarshal(row.Summary, &runtime) == nil && runtime.Kind != nil {
				runtimeKindKnown = true
				if *runtime.Kind == "subagent" {
					childSession = true
				}
			}
		}
		if !infoFound && !runtimeKindKnown {
			childSession = true
		}
		result := DeleteSessionFileAfterRemoved(input.SessionPath, func(path string) {
			s.invalidatePassiveCatalog()
			if childSession {
				ledger, err := s.rlmSpawnLedgerFor(nil)
				if err == nil {
					captured, tombstoneErr := ledger.TombstoneChildPathWithUsage(canonical, "user", deleteUsage, deleteByModel)
					if tombstoneErr == nil && captured > 0 {
						s.noteDeletedChildUsageCaptured("saved_delete", captured)
					}
				}
			}
			s.sessionBindings.forgetFile(canonical)
			changed := s.RefreshDeletedDescendantUsage(request.ctx)
			removed := []string{}
			if row != nil {
				s.rosterMu.Lock()
				s.roster.Delete(row.AgentID)
				s.rosterMu.Unlock()
				removed = append(removed, row.AgentID)
			}
			s.PushRosterUpdate(changed, removed)
		})
		if !result.OK {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, result.Error)}}, true
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(id, kind, true, result, "")}}, true
	default:
		return ClientDispatchResult{}, false
	}
}
