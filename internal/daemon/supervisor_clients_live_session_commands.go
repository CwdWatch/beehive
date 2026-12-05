package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// isLiveSessionCommand reports whether this command belongs to this routing stage.
func isLiveSessionCommand(commandType string) bool {
	switch commandType {
	case "create", "send_message", "prompt", "prompt_and_wait", "cancel_prompt_admission", "complete_owned_session", "promote_owned_session", "retry_worker", "abort_compaction":
		return true
	default:
		return false
	}
}

// LiveSessionCommand reports whether a command is routed through the live-session handler.
func LiveSessionCommand(commandType string) bool {
	switch commandType {
	case "create", "send_message", "prompt", "prompt_and_wait", "cancel_prompt_admission", "complete_owned_session", "promote_owned_session", "retry_worker", "abort_compaction":
		return true
	default:
		return false
	}
}

// executeLiveSessionClientCommand handles supervisor-owned live-session commands before
// the generic worker router. Ordinary prompts remain in that router; admitted prompts
// need this stage so their cancellation token can be rewritten and tracked.
func (s *Supervisor) executeLiveSessionClientCommand(request clientCommandContext) (ClientDispatchResult, bool) {
	id, commandType := request.envelope.ID, request.envelope.Type
	respond := func(data any, err error) ClientDispatchResult {
		if err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, commandType, err.Error())}}
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(id, commandType, true, data, "")}}
	}
	switch request.command.Type {
	case "create":
		data, err := s.HandleCreate(request.ctx, request.command, request.clientID, s.liveReuseOperations())
		if err != nil {
			var rejection TypedCreateRejection
			if errors.As(err, &rejection) {
				idValue := id
				return ClientDispatchResult{Frames: [][]byte{ResponseLineBytes(ResponseFailure(&idValue, commandType, rejection.Message, &rejection.ErrorInfo))}}, true
			}
			return respond(nil, err), true
		}
		var decoded any
		if len(data) != 0 {
			_ = json.Unmarshal(data, &decoded)
		}
		return respond(decoded, nil), true
	case "send_message":
		response := s.HandleSendMessage(request.ctx, id, request.clientID, request.command.Payload)
		return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(response)}}, true
	case "prompt", "prompt_and_wait":
		var prompt struct {
			AdmissionID string `json:"admissionId"`
		}
		_ = json.Unmarshal(request.command.Payload, &prompt)
		if prompt.AdmissionID == "" {
			return ClientDispatchResult{}, false
		}
		return s.routeLivePromptAdmission(request, prompt.AdmissionID)
	case "cancel_prompt_admission":
		return s.cancelLivePromptAdmission(request), true
	case "complete_owned_session":
		return s.completeLiveOwnedSession(request), true
	case "promote_owned_session":
		return s.promoteLiveOwnedSession(request), true
	case "retry_worker":
		return s.retryLiveWorker(request), true
	case "abort_compaction":
		return s.abortLiveCompaction(request), true
	default:
		return ClientDispatchResult{}, false
	}
}

func (s *Supervisor) liveReuseOperations() ReuseOperations {
	return ReuseOperations{
		Residents: func(path string) ([]*ResidentWorker, error) { return s.registry.ListBySessionFile(path), nil },
		Stopping:  s.isStopping,
		EffectiveState: func(w *ResidentWorker) string {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.route.Connected && w.route.SessionReady {
				return "ready"
			}
			return w.Descriptor.Lifecycle
		},
		HolderAlive: func(w *ResidentWorker) (bool, error) { return w.routeState().Connected, nil },
		Waitable:    func(w *ResidentWorker) bool { return !s.isStopping(w) },
		OwnerClientID: func(w *ResidentWorker) string {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.Descriptor.OwnerClientID == nil {
				return ""
			}
			return *w.Descriptor.OwnerClientID
		},
		LiveActiveSessionID: func(w *ResidentWorker) string {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.Descriptor.RootActiveSessionID
		},
		RouteSummary: func(ctx context.Context, w *ResidentWorker) (json.RawMessage, error) {
			reply, err := s.RouteCommandReady(ctx, w, "get_state", json.RawMessage(`{}`), 30*time.Second, ClientRequest)
			if err != nil {
				return nil, err
			}
			response, err := reply.TypedResponse()
			if err != nil {
				return nil, err
			}
			if !response.Success {
				message := "worker refused state summary"
				if response.Error != nil {
					message = *response.Error
				}
				return nil, fmt.Errorf("%s", message)
			}
			return json.Marshal(response.Data)
		},
	}
}

func liveSessionFailure(req clientCommandContext, message string) ClientDispatchResult {
	return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(req.envelope.ID, req.envelope.Type, message)}}
}

func liveSessionSuccess(req clientCommandContext, data any) ClientDispatchResult {
	return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(req.envelope.ID, req.envelope.Type, true, data, "")}}
}

func liveSelector(command json.RawMessage) (string, bool) {
	return ClientActiveSessionSelector(command)
}

func (s *Supervisor) resolveLiveRetryTarget(selector string) (*ResidentWorker, error) {
	for _, worker := range s.registry.List() {
		if worker.IsIdentityQuarantined() {
			continue
		}
		worker.mu.Lock()
		matches := worker.Descriptor.RootActiveSessionID == selector || worker.Descriptor.RootSessionID != nil && *worker.Descriptor.RootSessionID == selector
		worker.mu.Unlock()
		if matches {
			return worker, nil
		}
	}
	var reboundTo string
	worker, err := s.registry.Resolve(selector)
	if err != nil {
		return nil, fmt.Errorf("Unknown active session: %s", selector)
	}
	return worker, nil
}

func (s *Supervisor) completeLiveOwnedSession(req clientCommandContext) ClientDispatchResult {
	selector, ok := liveSelector(req.command.Payload)
	if !ok {
		return liveSessionFailure(req, "complete_owned_session requires activeSessionId")
	}
	worker, err := s.resolveLiveRetryTarget(selector)
	if err != nil {
		return liveSessionFailure(req, err.Error())
	}
	worker.mu.Lock()
	owner := worker.Descriptor.OwnerClientID
	owns := owner != nil && *owner == req.clientID
	worker.mu.Unlock()
	if !owns {
		return liveSessionFailure(req, "Session is not owned by this client")
	}
	if err := s.stopWorker(req.ctx, worker); err != nil {
		return liveSessionFailure(req, "Failed to persist the session stop: "+err.Error())
	}
	return liveSessionSuccess(req, nil)
}

func (s *Supervisor) promoteLiveOwnedSession(req clientCommandContext) ClientDispatchResult {
	selector, ok := liveSelector(req.command.Payload)
	if !ok {
		return liveSessionFailure(req, "promote_owned_session requires activeSessionId")
	}
	worker, err := s.resolveLiveRetryTarget(selector)
	if err != nil {
		return liveSessionFailure(req, err.Error())
	}
	worker.mu.Lock()
	owner := worker.Descriptor.OwnerClientID
	if owner != nil && *owner == req.clientID {
		if worker.Descriptor.Rest == nil {
			worker.Descriptor.Rest = make(map[string]json.RawMessage)
		}
		marker, _ := json.Marshal(*owner)
		worker.Descriptor.OwnerClientID = nil
		worker.Descriptor.Rest["promotedOwnerClientId"] = marker
		if err := PersistWorker(worker.DescriptorPath, worker.Descriptor); err != nil {
			worker.mu.Unlock()
			return liveSessionFailure(req, err.Error())
		}
		worker.mu.Unlock()
		worker.ClearLaunchEnv()
		return liveSessionSuccess(req, s.liveRetrySummary(req.ctx, worker))
	}
	var promotedOwner string
	_ = json.Unmarshal(worker.Descriptor.Rest["promotedOwnerClientId"], &promotedOwner)
	promoted := owner == nil && promotedOwner == req.clientID
	worker.mu.Unlock()
	if !promoted {
		return liveSessionFailure(req, "Session is not owned by this client")
	}
	return liveSessionSuccess(req, s.liveRetrySummary(req.ctx, worker))
}

func (s *Supervisor) retryLiveWorker(req clientCommandContext) ClientDispatchResult {
	selector, ok := liveSelector(req.command.Payload)
	if !ok {
		return liveSessionFailure(req, "retry_worker requires activeSessionId")
	}
	worker, err := s.resolveLiveRetryTarget(selector)
	if err != nil {
		return liveSessionFailure(req, err.Error())
	}
	worker.mu.Lock()
	if owner := worker.Descriptor.OwnerClientID; owner != nil && *owner != req.clientID {
		worker.mu.Unlock()
		return liveSessionFailure(req, "Unknown active session: "+selector)
	}
	worker.mu.Unlock()
	if s.isStopping(worker) {
		return liveSessionFailure(req, "Session worker is stopping; retry after it finishes")
	}
	worker.mu.Lock()
	worker.consecutiveFailures = 0
	worker.Descriptor.ConsecutiveFailures = 0
	worker.Descriptor.StopRequestedAt, worker.Descriptor.ArchiveOnStop = nil, nil
	worker.Descriptor.Lifecycle = "recovering"
	lastError := worker.Descriptor.LastError
	connected := worker.route.Connected
	if err := PersistWorker(worker.DescriptorPath, worker.Descriptor); err != nil {
		worker.mu.Unlock()
		return liveSessionFailure(req, err.Error())
	}
	worker.mu.Unlock()
	if !connected {
		worker.mu.Lock()
		worker.monitorEpoch++
		worker.mu.Unlock()
		s.CloseChildrenOfDeadParent(req.ctx, worker)
		process, err := s.RelaunchWorker(req.ctx, worker)
		if err != nil {
			if lastError != nil {
				return liveSessionFailure(req, *lastError)
			}
			return liveSessionFailure(req, err.Error())
		}
		s.ArmWorkerMonitor(worker, process)
	}
	worker.mu.Lock()
	worker.Descriptor.Lifecycle = "ready"
	_ = PersistWorker(worker.DescriptorPath, worker.Descriptor)
	worker.mu.Unlock()
	return liveSessionSuccess(req, s.liveRetrySummary(req.ctx, worker))
}

func (s *Supervisor) routeLivePromptAdmission(req clientCommandContext, admissionID string) (ClientDispatchResult, bool) {
	selector, ok := liveSelector(req.command.Payload)
	if !ok {
		return liveSessionFailure(req, "Prompt requires activeSessionId"), true
	}
	table := &req.connection.pause.PromptAdmissions
	key := promptAdmissionKey(selector, admissionID)
	table.mu.Lock()
	admission, found := table.admissions[key]
	table.mu.Unlock()
	if !found {
		return ClientDispatchResult{}, false
	}
	if admission.Status == AdmissionCancelled {
		return liveSessionFailure(req, "Prompt admission was cancelled."), true
	}
	worker, err := s.registry.Resolve(selector)
	if err != nil {
		worker = s.BindingTarget(selector)
		if worker == nil {
			return liveSessionFailure(req, "Unknown active session: "+selector), true
		}
		current := s.RebindConnection(selector, worker, req.connection.attached)
		reboundTo = current
		rekey := promptAdmissionKey(current, admissionID)
		if table.Rekey(key, rekey) {
			key = rekey
		}
	}
	table.mu.Lock()
	admission, found = table.admissions[key]
	if !found {
		table.mu.Unlock()
		return ClientDispatchResult{}, false
	}
	if admission.Status == AdmissionCancelled {
		table.mu.Unlock()
		return liveSessionFailure(req, "Prompt admission was cancelled."), true
	}
	admission.WorkerID = worker.WorkerID
	admission.WorkerActiveSessionID = worker.WorkerID
	table.admissions[key] = admission
	table.mu.Unlock()
	commandType, payload, err := ClientCommandPayload(req.command.Payload, req.clientID)
	if err != nil {
		return liveSessionFailure(req, err.Error()), true
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(payload, &fields); err != nil {
		return liveSessionFailure(req, err.Error()), true
	}
	admitted, _ := json.Marshal(admission.WorkerAdmissionID)
	fields["admissionId"] = admitted
	if reboundTo != "" {
		fields["activeSessionId"], _ = json.Marshal(reboundTo)
	}
	payload, err = json.Marshal(fields)
	if err != nil {
		return liveSessionFailure(req, err.Error()), true
	}
	reply, err := s.RouteCommandReady(req.ctx, worker, commandType, payload, time.Duration(ClientRouteTimeout(req.command))*time.Millisecond, ClientRequest)
	if err != nil {
		removeLiveAdmission(table, key)
		return liveSessionFailure(req, err.Error()), true
	}
	response, err := reply.TypedResponse()
	if err != nil {
		removeLiveAdmission(table, key)
		return liveSessionFailure(req, err.Error()), true
	}
	if response.Success {
		table.mu.Lock()
		current, exists := table.admissions[key]
		if exists {
			current.Status = AdmissionOwned
			table.admissions[key] = current
		}
		table.mu.Unlock()
	}
	removeLiveAdmission(table, key)
	response.ID = &req.envelope.ID
	return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(response)}}, true
}

func (s *Supervisor) cancelLivePromptAdmission(req clientCommandContext) ClientDispatchResult {
	var input struct {
		ActiveSessionID string `json:"activeSessionId"`
		AdmissionID     string `json:"admissionId"`
		CancelOwned     *bool  `json:"cancelOwned"`
	}
	if json.Unmarshal(req.command.Payload, &input) != nil || input.ActiveSessionID == "" || input.AdmissionID == "" {
		return liveSessionFailure(req, "cancel_prompt_admission requires activeSessionId and admissionId")
	}
	table := &req.connection.pause.PromptAdmissions
	key := promptAdmissionKey(input.ActiveSessionID, input.AdmissionID)
	if _, exists := table.Status(input.ActiveSessionID, input.AdmissionID); !exists {
		rebound := false
		if worker := s.BindingTarget(input.ActiveSessionID); worker != nil {
			if _, exists := table.Status(worker.WorkerID, input.AdmissionID); exists {
				key = promptAdmissionKey(worker.WorkerID, input.AdmissionID)
				rebound = true
			}
		}
		if !rebound {
			table.mu.Lock()
			candidate, unique := "", true
			for storedKey := range table.admissions {
				if strings.HasSuffix(storedKey, "\x00"+input.AdmissionID) {
					if candidate != "" {
						unique = false
						break
					}
					candidate = storedKey
				}
			}
			table.mu.Unlock()
			if unique && candidate != "" {
				key = candidate
			}
		}
	}
	table.mu.Lock()
	admission, found := table.admissions[key]
	if !found {
		table.mu.Unlock()
		return liveSessionSuccess(req, map[string]any{"status": "unknown"})
	}
	if admission.Status == AdmissionWaiting && admission.WorkerID == "" {
		admission.Status = AdmissionCancelled
		table.admissions[key] = admission
	}
	status := admission.Status
	table.mu.Unlock()
	statusName := map[AdmissionStatus]string{AdmissionWaiting: "waiting", AdmissionOwned: "owned", AdmissionCancelled: "cancelled"}[status]
	if status == AdmissionWaiting && admission.WorkerID != "" {
		payload := map[string]any{"activeSessionId": admission.WorkerActiveSessionID, "admissionId": admission.WorkerAdmissionID}
		if input.CancelOwned != nil && *input.CancelOwned {
			payload["cancelOwned"] = true
		}
		data, _ := json.Marshal(payload)
		worker := s.registry.Get(admission.WorkerID)
		if worker == nil {
			statusName = "cancelled"
		} else {
			reply, err := s.RouteCommandReady(req.ctx, worker, "cancel_prompt_admission", data, 5*time.Second, SupervisorInternal)
			if err != nil {
				return liveSessionFailure(req, err.Error())
			}
			response, err := reply.TypedResponse()
			if err != nil {
				return liveSessionFailure(req, err.Error())
			}
			var result struct {
				Status string `json:"status"`
			}
			if response.Data != nil {
				encoded, _ := json.Marshal(response.Data)
				_ = json.Unmarshal(encoded, &result)
			}
			if result.Status == "" {
				result.Status = "unknown"
			}
			table.mu.Lock()
			if current, exists := table.admissions[key]; exists {
				switch result.Status {
				case "owned":
					current.Status = AdmissionOwned
				case "cancelled":
					current.Status = AdmissionCancelled
				default:
					if current.Status != AdmissionCancelled {
						current.Status = AdmissionWaiting
					}
				}
				table.admissions[key] = current
			}
			table.mu.Unlock()
			response.ID = &req.envelope.ID
			return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(response)}}
		}
	}
	return liveSessionSuccess(req, map[string]any{"status": statusName})
}

func (s *Supervisor) abortLiveCompaction(req clientCommandContext) ClientDispatchResult {
	selector, ok := liveSelector(req.command.Payload)
	if !ok {
		return liveSessionFailure(req, "abort_compaction requires activeSessionId")
	}
	resolution := s.ResolveClientRouteTarget(req.ctx, req.command.Payload, selector, req.connection.attached)
	if resolution.Error != "" {
		return liveSessionFailure(req, resolution.Error)
	}
	if resolution.Handled || resolution.Worker == nil {
		return liveSessionFailure(req, "Unknown active session: "+selector)
	}
	worker := resolution.Worker
	epoch, armed := worker.Compaction().RequestAbort()
	commandType, payload, err := ClientCommandPayload(req.command.Payload, req.clientID)
	if err != nil {
		return liveSessionFailure(req, err.Error())
	}
	forward := func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(AbortForwardTimeoutMS)*time.Millisecond)
		defer cancel()
		reply, routeErr := s.RouteCommandReady(ctx, worker, commandType, payload, time.Duration(AbortForwardTimeoutMS)*time.Millisecond, SupervisorInternal)
		if routeErr != nil {
			return false
		}
		response, responseErr := reply.TypedResponse()
		return responseErr == nil && response.Success
	}
	if armed {
		go func() { _ = forward() }()
	} else {
		done := make(chan bool, 1)
		go func() { done <- forward() }()
		select {
		case succeeded := <-done:
			if succeeded {
				return liveSessionSuccess(req, nil)
			}
		case <-time.After(time.Duration(AbortForwardTimeoutMS) * time.Millisecond):
		}
		epoch = worker.Compaction().ArmAbortedFallback(worker.Descriptor.RootActiveSessionID)
	}
	go func() {
		timer := time.NewTimer(time.Duration(AbortGraceMS) * time.Millisecond)
		defer timer.Stop()
		<-timer.C
		terminal := worker.Compaction().DeclareTerminalIfUnresolved(epoch)
		if terminal == nil || s.compactionJournal == nil {
			return
		}
		descriptor := worker.DescriptorSnapshot()
		var sessionFile *string
		if descriptor.SessionFile != "" {
			sessionFile = &descriptor.SessionFile
		}
		record := TerminalCompactionRecord{Version: 1, Type: "terminal_compaction", ActiveSessionID: terminal.ActiveSessionID, SessionFile: sessionFile, Reason: terminal.Reason, DeclaredAt: NowISO()}
		if err := s.compactionJournal.Declare(record); err != nil {
			s.logLine(fmt.Sprintf("failed to journal terminal compaction for %s: %v", terminal.ActiveSessionID, err))
			return
		}
		s.noteCompactionAbortDeclared()
		var severity *string
		if terminal.Reason == "manual" {
			value := "error"
			severity = &value
		}
		event, _ := json.Marshal(map[string]any{"type": "session_event", "activeSessionId": terminal.ActiveSessionID, "event": CompactionEndUnsuccessful(terminal.Reason, true, nil, severity, nil)})
		s.PublishWorkerSessionEvent(context.Background(), terminal.ActiveSessionID, event)
	}()
	return liveSessionSuccess(req, nil)
}

func (s *Supervisor) liveRetrySummary(ctx context.Context, worker *ResidentWorker) any {
	reply, err := s.RouteCommandReady(ctx, worker, "get_state", json.RawMessage(`{}`), 30*time.Second, SupervisorInternal)
	if err != nil {
		return nil
	}
	response, err := reply.TypedResponse()
	if err != nil || !response.Success {
		return nil
	}
	return response.Data
}

func removeLiveAdmission(table *PromptAdmissionTable, key string) {
	const separator = "\x00"
	index := strings.LastIndex(key, separator)
	if index >= 0 {
		table.Remove(key[:index], key[index+1:])
	}
}
