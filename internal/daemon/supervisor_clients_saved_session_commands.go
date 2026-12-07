package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

// marshalSavedCatalogFrame preserves the insertion order of the Rust catalog frames.
func marshalSavedCatalogFrame(frame map[string]any) ([]byte, error) {
	base := struct {
		ID      any `json:"id"`
		Type    any `json:"type"`
		Command any `json:"command"`
	}{frame["id"], frame["type"], frame["command"]}
	var value any
	switch frame["type"] {
	case "session_list_item":
		value = struct {
			ID              any `json:"id"`
			Type            any `json:"type"`
			Command         any `json:"command"`
			Session         any `json:"session"`
			ActiveSessionID any `json:"activeSessionId,omitempty"`
		}{base.ID, base.Type, base.Command, frame["session"], frame["activeSessionId"]}
	case "session_list_progress":
		value = struct {
			ID              any `json:"id"`
			Type            any `json:"type"`
			Command         any `json:"command"`
			Loaded          any `json:"loaded"`
			Total           any `json:"total"`
			ActiveSessionID any `json:"activeSessionId,omitempty"`
		}{base.ID, base.Type, base.Command, frame["loaded"], frame["total"], frame["activeSessionId"]}
	default:
		return nil, fmt.Errorf("unknown saved catalog frame type %v", frame["type"])
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return types.LiteralSerdeJSONEscapes(encoded), nil
}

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
			frame, err := marshalSavedCatalogFrame(event)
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
		sessionIDs := searchSessionContent(dir, input.Query)
		if sessionIDs == nil {
			sessionIDs = []string{}
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(id, kind, true, map[string]any{"sessionIds": sessionIDs}, "")}}, true
	case "rename_saved_session":
		var input struct {
			SessionPath     string  `json:"sessionPath"`
			Name            string  `json:"name"`
			ActiveSessionID *string `json:"activeSessionId"`
		}
		if err := json.Unmarshal(request.command.Payload, &input); err != nil {
			return fail(err), true
		}
		name := strings.TrimSpace(input.Name)
		if name == "" {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, "Session name must not be empty")}}, true
		}
		scope, err := s.savedSessionNameScope(input.SessionPath, name)
		if err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, err.Error())}}, true
		}
		key := ReservationKey(scope)
		s.mu.Lock()
		if _, exists := s.pendingSessionNames[key]; exists {
			s.mu.Unlock()
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, NameUnavailableError(name, scope.Depth))}}, true
		}
		s.pendingSessionNames[key] = struct{}{}
		s.mu.Unlock()
		reservation := &SessionNameReservation{supervisor: s, key: key}
		defer reservation.Release()
		if err := s.assertFamilyNameAvailable(scope); err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, err.Error())}}, true
		}
		if input.ActiveSessionID != nil {
			resolution := s.ResolveClientRouteTarget(request.ctx, request.command.Payload, *input.ActiveSessionID, request.connection.attached)
			if resolution.Error != "" {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, resolution.Error)}}, true
			}
			typeName, payload, err := ClientCommandPayload(request.command.Payload, request.clientID)
			if err != nil {
				return fail(err), true
			}
			if resolution.ReboundTo != "" {
				var fields map[string]json.RawMessage
				if json.Unmarshal(payload, &fields) == nil {
					fields["activeSessionId"], _ = json.Marshal(resolution.ReboundTo)
					payload, _ = json.Marshal(fields)
				}
			}
			reply, err := s.RouteCommandReady(request.ctx, resolution.Worker, typeName, payload, 30*time.Second, ClientRequest)
			if err != nil {
				return fail(err), true
			}
			return ClientDispatchResult{Frames: [][]byte{stampClientResponse(reply.RelayedPayload(), id, kind)}}, true
		}
		if err := AppendSavedSessionName(input.SessionPath, name); err != nil {
			return fail(err), true
		}
		ledger, err := s.rlmSpawnLedgerFor(nil)
		if err != nil {
			s.logLine("failed to append RLM ledger rename: " + err.Error())
		} else if err := ledger.AppendRenameByChildPath(input.SessionPath, name); err != nil {
			s.logLine("failed to append RLM ledger rename: " + err.Error())
		}
		var changed []AgentRosterEntry
		s.rosterMu.Lock()
		if row := s.roster.BySessionFile(input.SessionPath); row != nil {
			var summary map[string]json.RawMessage
			if json.Unmarshal(row.Summary, &summary) == nil {
				encoded, _ := json.Marshal(name)
				summary["sessionName"] = encoded
				raw, _ := json.Marshal(summary)
				changed = append(changed, s.roster.WriteSummary(raw, row.WorkerID, row.StatusLabel))
			}
		}
		s.rosterMu.Unlock()
		if len(changed) != 0 {
			s.PushRosterUpdate(changed, nil)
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
		canonical := CanonicalSessionPath(input.SessionPath)
		s.rosterMu.Lock()
		row := s.roster.BySessionFile(canonical)
		s.rosterMu.Unlock()
		if row != nil {
			var summary struct {
				ActiveSessionID *string `json:"activeSessionId"`
				RuntimeKind     *string `json:"runtimeKind"`
			}
			if json.Unmarshal(row.Summary, &summary) == nil && summary.ActiveSessionID != nil && *summary.ActiveSessionID != "" {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, "Cannot delete the currently active session")}}, true
			}
		}
		if worker := s.registry.FindBySessionFile(input.SessionPath); worker != nil {
			descriptor := worker.DescriptorSnapshot()
			if descriptor.OwnerClientID != nil && *descriptor.OwnerClientID != request.clientID {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, unknownActiveSession(input.SessionPath))}}, true
			}
			if !s.IsLiveConnectedWorker(worker) {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, kind, "Session worker is recovering; retry the delete once it is reachable")}}, true
			}
			typeName, payload, err := ClientCommandPayload(request.command.Payload, request.clientID)
			if err != nil {
				return fail(err), true
			}
			reply, err := s.RouteCommandReady(request.ctx, worker, typeName, payload, 30*time.Second, ClientRequest)
			if err != nil {
				return fail(err), true
			}
			if response, err := reply.TypedResponse(); err == nil {
				if data, ok := response.Data.(map[string]any); ok {
					if deleted, ok := data["ok"].(bool); ok && deleted {
						s.sessionBindings.forgetFile(canonical)
					}
				}
			}
			return ClientDispatchResult{Frames: [][]byte{stampClientResponse(reply.RelayedPayload(), id, kind)}}, true
		}
		var runtimeKind *string
		if row != nil {
			var summary struct {
				RuntimeKind *string `json:"runtimeKind"`
			}
			if json.Unmarshal(row.Summary, &summary) == nil {
				runtimeKind = summary.RuntimeKind
			}
		}
		capture := captureSavedSessionDelete(input.SessionPath, runtimeKind)
		result := DeleteSessionFile(input.SessionPath)
		if result.OK {
			s.invalidatePassiveCatalog()
			if capture.child {
				ledger, err := s.rlmSpawnLedgerFor(nil)
				if err != nil {
					s.logLine("failed to append RLM ledger delete tombstone: " + err.Error())
				} else {
					captured, err := tombstoneSavedSessionDeleteCaptured(ledger, capture)
					if err != nil {
						s.logLine("failed to append RLM ledger delete tombstone: " + err.Error())
					} else if captured > 0 {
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
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(id, kind, true, result, "")}}, true
	default:
		return ClientDispatchResult{}, false
	}
}
