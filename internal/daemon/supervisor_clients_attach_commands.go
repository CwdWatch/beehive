package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// isAttachCommand reports whether this command belongs to this routing stage.
func isAttachCommand(commandType string) bool {
	switch commandType {
	case "acquire_session_input_pause", "release_session_input_pause", "detach", "reattach":
		return true
	default:
		return false
	}
}

// AttachEventName selects the lifecycle event for a client attach-family command.
func AttachEventName(commandType string) string {
	if commandType == "reattach" {
		return "reattach"
	}
	return "attach"
}

// DetachShouldSucceed reports whether an unknown selector is the special detach
// case that succeeds without detaching any session.
func DetachShouldSucceed(commandType, errorText string) bool {
	return commandType == "detach" && isUnknownActiveSession(errorText)
}

func (s *Supervisor) executeAttachClientCommand(req clientCommandContext) (ClientDispatchResult, bool) {
	if !isAttachCommand(req.command.Type) {
		return ClientDispatchResult{}, false
	}
	command := req.envelope.Command
	selector, hasSelector := ClientActiveSessionSelector(command)
	if req.command.Type == "detach" {
		var attached []string
		if req.connection.attached != nil {
			attached = req.connection.attached.SessionIDs()
		}
		marked := BeginDetachPauseBookkeeping(req.connection.pause, detachSelectorPointer(selector, hasSelector), attached)
		result := s.routeAttachCommand(req, selector)
		if len(result.Frames) > 0 && responseSuccessFrame(result.Frames[0]) {
			s.releaseClientPausesForSessions(req, marked)
		}
		return result, true
	}
	if req.command.Type == "acquire_session_input_pause" {
		return s.acquireClientInputPause(req), true
	}
	if req.command.Type == "release_session_input_pause" {
		return s.releaseClientInputPause(req), true
	}
	if req.command.Type == "reattach" {
		result := s.routeAttachCommand(req, selector)
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(command, &fields)
		var cleared []string
		for _, key := range []string{"activeSessionId", "targetActiveSessionId"} {
			var id string
			_ = json.Unmarshal(fields[key], &id)
			if id != "" {
				cleared = append(cleared, id)
			}
		}
		if len(cleared) > 1 {
			if worker, err := s.registry.Resolve(cleared[1]); err == nil {
				cleared = append(cleared, worker.WorkerID)
			}
		}
		ClearDetachingAfterReattach(req.connection.pause, cleared)
		return result, true
	}
	return s.routeAttachCommand(req, selector), true
}

func detachSelectorPointer(value string, ok bool) *string {
	if !ok {
		return nil
	}
	return &value
}

func (s *Supervisor) routeAttachCommand(req clientCommandContext, selector string) ClientDispatchResult {
	resolved := s.ResolveClientRouteTarget(req.ctx, req.envelope.Command, selector, req.connection.attached)
	if resolved.Handled {
		if len(resolved.Frames) > 0 {
			return ClientDispatchResult{Frames: [][]byte{stampClientResponse(resolved.Frames[0], req.envelope.ID, req.command.Type)}}
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(req.envelope.ID, req.command.Type, true, nil, "")}}
	}
	if resolved.Error != "" {
		if DetachShouldSucceed(req.command.Type, resolved.Error) {
			return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(req.envelope.ID, req.command.Type, true, nil, "")}}
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(req.envelope.ID, req.command.Type, resolved.Error)}}
	}
	typeName, payload, err := ClientCommandPayload(req.envelope.Command, req.clientID)
	if err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(req.envelope.ID, req.command.Type, err.Error())}}
	}
	reply, err := s.RouteCommandReady(req.ctx, resolved.Worker, typeName, payload, time.Duration(ClientRouteTimeout(req.command))*time.Millisecond, ClientRequest)
	if err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(req.envelope.ID, req.command.Type, err.Error())}}
	}
	if req.command.Type == "reattach" {
		var response struct {
			Success bool `json:"success"`
			Data    struct {
				ActiveSessionID string `json:"activeSessionId"`
			} `json:"data"`
		}
		if json.Unmarshal(reply.RelayedPayload(), &response) == nil && response.Success && response.Data.ActiveSessionID != "" {
			s.noteClientAttached(req.command.Type, resolved.Worker, req.connection.attached, response.Data.ActiveSessionID)
		}
	}
	return ClientDispatchResult{Frames: [][]byte{stampClientResponse(reply.RelayedPayload(), req.envelope.ID, req.command.Type)}}
}

func responseSuccessFrame(frame []byte) bool {
	var v struct {
		Success bool `json:"success"`
	}
	return json.Unmarshal(frame, &v) == nil && v.Success
}

func (s *Supervisor) releaseClientPausesForSessions(req clientCommandContext, sessions []string) {
	set := make(map[string]struct{}, len(sessions))
	for _, id := range sessions {
		set[id] = struct{}{}
	}
	for _, lease := range s.inputPauses.RemoveSessions(req.connection.pause.ConnectionID(), set) {
		worker := s.registry.Get(lease.WorkerID)
		if worker == nil {
			continue
		}
		payload, _ := json.Marshal(map[string]any{"type": "release_session_input_pause", "pauseId": lease.PauseID, "activeSessionId": lease.ActiveSessionID, "clientId": req.clientID})
		_, _ = s.RouteCommandReady(context.Background(), worker, "release_session_input_pause", payload, time.Second, SupervisorInternal)
	}
}

func (s *Supervisor) acquireClientInputPause(req clientCommandContext) ClientDispatchResult {
	var args struct {
		ActiveSessionID string `json:"activeSessionId"`
		LeaseKey        string `json:"leaseKey"`
	}
	if err := json.Unmarshal(req.envelope.Command, &args); err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(req.envelope.ID, req.command.Type, err.Error())}}
	}
	forward := func(workerID, sessionID, lease, _ string) (string, error) {
		worker := s.registry.Get(workerID)
		if worker == nil {
			return "", fmt.Errorf("Session worker is not available: %s", workerID)
		}
		payload, _ := json.Marshal(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": sessionID, "leaseKey": lease, "clientId": req.clientID})
		reply, err := s.RouteCommandReady(req.ctx, worker, "acquire_session_input_pause", payload, time.Duration(ClientRouteTimeout(req.command))*time.Millisecond, ClientRequest)
		if err != nil {
			return "", err
		}
		var result struct {
			Data struct {
				PauseID string `json:"pauseId"`
			} `json:"data"`
			PauseID string `json:"pauseId"`
		}
		if err := json.Unmarshal(reply.RelayedPayload(), &result); err != nil {
			return "", err
		}
		if result.Data.PauseID != "" {
			return result.Data.PauseID, nil
		}
		return result.PauseID, nil
	}
	resolve := func(selector string) (string, string, error) {
		route := s.ResolveClientRouteTarget(req.ctx, req.envelope.Command, selector, req.connection.attached)
		if route.Worker == nil {
			if route.Error != "" {
				return "", "", fmt.Errorf("%s", route.Error)
			}
			return "", "", fmt.Errorf("Session worker is not available")
		}
		return route.Worker.WorkerID, selector, nil
	}
	result, err := AcquireSessionInputPause(req.connection.pause, s.inputPauses, args.ActiveSessionID, args.LeaseKey, req.clientID, resolve, forward)
	if err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(req.envelope.ID, req.command.Type, err.Error())}}
	}
	return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(req.envelope.ID, req.command.Type, true, map[string]any{"pauseId": result.PauseID}, "")}}
}

func (s *Supervisor) releaseClientInputPause(req clientCommandContext) ClientDispatchResult {
	var args struct {
		ActiveSessionID string `json:"activeSessionId"`
		PauseID         string `json:"pauseId"`
	}
	if err := json.Unmarshal(req.envelope.Command, &args); err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(req.envelope.ID, req.command.Type, err.Error())}}
	}
	forward := func(workerID, sessionID, pauseID, _ string) error {
		worker := s.registry.Get(workerID)
		if worker == nil {
			return fmt.Errorf("Session worker is not available: %s", workerID)
		}
		payload, _ := json.Marshal(map[string]any{"type": "release_session_input_pause", "activeSessionId": sessionID, "pauseId": pauseID, "clientId": req.clientID})
		_, err := s.RouteCommandReady(req.ctx, worker, "release_session_input_pause", payload, time.Duration(ClientRouteTimeout(req.command))*time.Millisecond, ClientRequest)
		return err
	}
	outcome, err := ReleaseSessionInputPause(req.connection.pause, s.inputPauses, args.ActiveSessionID, args.PauseID, func(workerID string) bool { return s.registry.Get(workerID) != nil }, forward)
	if err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(req.envelope.ID, req.command.Type, err.Error())}}
	}
	if message := PauseLeaseError(outcome, args.PauseID); message != "" {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(req.envelope.ID, req.command.Type, message)}}
	}
	return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(req.envelope.ID, req.command.Type, true, nil, "")}}
}
