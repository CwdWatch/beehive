package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

const SendMessageWorkerRequestTimeoutMS = 30_000

type WakeOutcomeKind uint8

const (
	WakeOutcomeWoken WakeOutcomeKind = iota + 1
	WakeOutcomeUnknown
	WakeOutcomeFailed
)

type WakeOutcome struct {
	Kind     WakeOutcomeKind
	Resident *ResidentWorker
	Message  string
}

// LedgerChildEdge is the selector-facing portion of a persisted child edge.
type LedgerChildEdge struct {
	Name    string
	ChildID string
	Child   string
}

// LedgerEdgeMatches accepts the child name, id, or session-file stem.
func LedgerEdgeMatches(edge LedgerChildEdge, selector string) bool {
	return edge.Name == selector || edge.ChildID == selector || filepath.Base(edge.Child) != "" && trimExtension(filepath.Base(edge.Child)) == selector
}

func trimExtension(path string) string {
	ext := filepath.Ext(path)
	return path[:len(path)-len(ext)]
}

// SenderEndpointFromSummary builds the sender wire object and preserves its durable family edge.
func SenderEndpointFromSummary(summary map[string]any, clientID string) map[string]any {
	active, hasActiveID := summary["activeSessionId"]
	if !hasActiveID {
		active = summary["id"]
	}
	runtime, hasRuntimeKind := summary["runtimeKind"]
	if !hasRuntimeKind {
		runtime = "top-level"
	}
	sender := map[string]any{"activeSessionId": active, "sessionId": summary["sessionId"], "runtimeKind": runtime, "clientId": clientID}
	if name, ok := summary["sessionName"].(string); ok && name != "" {
		sender["sessionName"] = name
	}
	for _, field := range []string{"parentActiveSessionId", "parentSessionId", "parentSessionPath"} {
		if value, ok := summary[field].(string); ok && value != "" {
			sender[field] = value
		}
	}
	return sender
}

// HandleSendMessage resolves source and target workers, revives a saved target when needed,
// refuses self-targeting, and routes the delivery as supervisor traffic.
func (s *Supervisor) HandleSendMessage(ctx context.Context, commandID, clientID string, command json.RawMessage) DaemonResponse {
	var input struct {
		TargetActiveSessionID string  `json:"targetActiveSessionId"`
		Message               string  `json:"message"`
		MessageID             string  `json:"messageId"`
		FromActiveSessionID   *string `json:"fromActiveSessionId"`
		DeliveryMode          *string `json:"deliveryMode"`
		Priority              *string `json:"priority"`
		ExactResidentOnly     bool    `json:"exactResidentOnly"`
		InboxOnly             bool    `json:"inboxOnly"`
	}
	if err := json.Unmarshal(command, &input); err != nil {
		return responseFailure(&commandID, "send_message", "invalid command: "+err.Error(), nil)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(command, &fields); err != nil {
		return responseFailure(&commandID, "send_message", "invalid command: "+err.Error(), nil)
	}
	if _, ok := fields["targetActiveSessionId"]; !ok {
		return responseFailure(&commandID, "send_message", "invalid command: missing targetActiveSessionId", nil)
	}
	if _, ok := fields["message"]; !ok {
		return responseFailure(&commandID, "send_message", "invalid command: missing message", nil)
	}
	fail := func(message string) DaemonResponse {
		return responseFailure(&commandID, "send_message", message, nil)
	}
	var source *ResidentWorker
	if input.FromActiveSessionID != nil {
		var err error
		source, err = s.registry.Resolve(*input.FromActiveSessionID)
		if err != nil {
			return fail(unknownActiveSession(*input.FromActiveSessionID))
		}
	}
	var sourceSummary map[string]any
	var target *ResidentWorker
	if input.ExactResidentOnly {
		target = s.registry.Get(input.TargetActiveSessionID)
		if target == nil || target.IsIdentityQuarantined() {
			return fail("No active resident session exactly matches: " + input.TargetActiveSessionID)
		}
	} else {
		var err error
		target, err = s.registry.Resolve(input.TargetActiveSessionID)
		if err != nil {
			if source != nil {
				sourceSummary, err = s.sourceWorkerSummary(ctx, source)
				if err != nil {
					return fail(err.Error())
				}
			}
			var outcome WakeOutcome
			if s.sessionBindings != nil {
				if binding := s.sessionBindings.bindingFor(input.TargetActiveSessionID); binding != nil {
					outcome = s.wakeBoundSession(ctx, binding)
				}
			}
			if outcome.Kind == 0 {
				outcome = s.wakeSavedTarget(ctx, err, input.TargetActiveSessionID, source, sourceSummary)
			}
			if outcome.Kind == WakeOutcomeUnknown {
				if rosterOutcome, found := s.wakeRosterSession(ctx, input.TargetActiveSessionID); found {
					outcome = rosterOutcome
				}
			}
			switch outcome.Kind {
			case WakeOutcomeWoken:
				target = outcome.Resident
			case WakeOutcomeUnknown:
				return fail(unknownActiveSession(input.TargetActiveSessionID))
			case WakeOutcomeFailed:
				return fail(outcome.Message)
			default:
				return fail("invalid saved-session wake outcome")
			}
		}
	}
	if source != nil && source == target {
		return fail("Agent messaging cannot target the sending session")
	}
	var sender any = map[string]any{"clientId": clientID}
	if source != nil {
		if sourceSummary == nil {
			var err error
			sourceSummary, err = s.sourceWorkerSummary(ctx, source)
			if err != nil {
				return fail(err.Error())
			}
		}
		sender = SenderEndpointFromSummary(sourceSummary, clientID)
	}
	if input.MessageID == "" {
		input.MessageID = core.CreateAgentSessionMessageID()
	}
	payloadFields := map[string]any{
		"targetActiveSessionId": target.WorkerID,
		"messageId":             input.MessageID,
		"message":               input.Message,
		"sender":                sender,
	}
	if mode, exists := fields["deliveryMode"]; exists {
		payloadFields["deliveryMode"] = mode
	}
	if input.Priority != nil {
		payloadFields["priority"] = *input.Priority
	}
	if input.InboxOnly {
		payloadFields["inboxOnly"] = true
	}
	payload, err := json.Marshal(payloadFields)
	if err != nil {
		return fail("invalid delivery command: " + err.Error())
	}
	response, err := s.routeCommandTyped(ctx, target, "worker_deliver_message", payload, time.Duration(SendMessageWorkerRequestTimeoutMS)*time.Millisecond, SupervisorInternal)
	if err != nil {
		return fail(err.Error())
	}
	if !response.Success {
		if response.Error != nil {
			return fail(*response.Error)
		}
		return fail("delivery failed")
	}
	return responseSuccess(&commandID, "send_message", response.Data)
}

func (s *Supervisor) sourceWorkerSummary(ctx context.Context, resident *ResidentWorker) (map[string]any, error) {
	response, err := s.routeCommandTyped(ctx, resident, "get_state", json.RawMessage(`{}`), time.Duration(SendMessageWorkerRequestTimeoutMS)*time.Millisecond, SupervisorInternal)
	if err != nil {
		return nil, err
	}
	if !response.Success {
		if response.Error != nil {
			return nil, fmt.Errorf("%s", *response.Error)
		}
		return nil, fmt.Errorf("source state unavailable")
	}
	summary, ok := response.Data.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("source session state unavailable")
	}
	return summary, nil
}

func (s *Supervisor) wakeSavedTarget(ctx context.Context, resolveErr error, selector string, source *ResidentWorker, sourceSummary map[string]any) WakeOutcome {
	if resolveErr == nil || !isUnknownActiveSession(resolveErr.Error()) {
		if resolveErr == nil {
			return WakeOutcome{Kind: WakeOutcomeUnknown}
		}
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: resolveErr.Error()}
	}
	cwd, _ := os.Getwd()
	if value, ok := sourceSummary["cwd"].(string); source != nil && ok && value != "" {
		cwd = value
	}
	sessionsDir, err := SessionsDir(s.options.AgentDir)
	if err != nil {
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
	}
	if source != nil {
		if dir := source.DescriptorSnapshot().SessionDir; dir != "" {
			sessionsDir, err = ExpandTilde(dir)
			if err != nil {
				return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
			}
		}
	}
	archiveDir := filepath.Join(s.options.AgentDir, "sessions-archive")
	type result struct {
		info *SessionInfo
		err  error
	}
	lookup := make(chan result, 1)
	go func() {
		info, lookupErr := resolveSavedSession(sessionsDir, archiveDir, selector, cwd)
		lookup <- result{info: info, err: lookupErr}
	}()
	var info *SessionInfo
	select {
	case <-ctx.Done():
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: ctx.Err().Error()}
	case <-time.After(time.Duration(RouteTimeoutMS) * time.Millisecond):
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: "the saved-session lookup exceeded the route budget; retry the command"}
	case found := <-lookup:
		if found.err != nil {
			return WakeOutcome{Kind: WakeOutcomeFailed, Message: found.err.Error()}
		}
		info = found.info
	}
	if info == nil {
		return s.wakeLedgerChild(ctx, selector)
	}
	sessionPath := info.Path
	if resident := s.registry.FindBySessionFile(sessionPath); resident != nil {
		return WakeOutcome{Kind: WakeOutcomeWoken, Resident: resident}
	}
	payload, err := json.Marshal(map[string]any{
		"sessionPath": sessionPath, "continueRecent": false, "noSession": nil,
		"name": nil, "config": map[string]any{"cwd": info.Cwd, "rlmDepth": info.RLMDepth},
		"runtimeMetadata": nil, "lifecycle": nil,
		"env": nil, "launchEnv": nil,
	})
	if err != nil {
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
	}
	return s.launchSavedSession(ctx, DaemonCommand{Type: "create", Payload: payload}, sessionPath)
}

func (s *Supervisor) wakeBoundSession(ctx context.Context, binding *sessionBinding) WakeOutcome {
	if binding.SessionFile == nil || binding.SessionID == nil {
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: "saved session binding has no durable identity"}
	}
	info, ok := ReadSessionInfo(*binding.SessionFile)
	if !ok || info.ID != *binding.SessionID {
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: "saved session binding no longer matches its session file"}
	}
	if resident := s.registry.FindBySessionFile(info.Path); resident != nil {
		descriptor := resident.DescriptorSnapshot()
		if descriptor.RootSessionID == nil || *descriptor.RootSessionID != *binding.SessionID {
			return WakeOutcome{Kind: WakeOutcomeFailed, Message: "resident session no longer matches its saved binding"}
		}
		return WakeOutcome{Kind: WakeOutcomeWoken, Resident: resident}
	}
	if info.RLMDepth > 0 {
		outcome := s.wakeLedgerChild(ctx, info.ID)
		if outcome.Kind != WakeOutcomeUnknown {
			return outcome
		}
		ledger, err := s.rlmSpawnLedgerFor(nil)
		if err != nil {
			return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
		}
		edges, _, err := ledger.EdgesWithDeletedChildren()
		if err != nil {
			return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
		}
		for _, edge := range edges {
			if edge.Deleted != nil && SameSessionFile(edge.Child, info.Path) {
				return WakeOutcome{Kind: WakeOutcomeFailed, Message: "saved child session has been deleted"}
			}
		}
	}
	config := map[string]any{"cwd": info.Cwd, "rlmDepth": info.RLMDepth}
	if info.ParentSessionPath != nil {
		config["parentSessionPath"] = *info.ParentSessionPath
	}
	payload, err := json.Marshal(map[string]any{"sessionPath": info.Path, "config": config})
	if err != nil {
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
	}
	return s.launchSavedSession(ctx, DaemonCommand{Type: "create", Payload: payload}, info.Path)
}

func (s *Supervisor) wakeLedgerChild(ctx context.Context, selector string) WakeOutcome {
	ledger, err := s.rlmSpawnLedgerFor(nil)
	if err != nil {
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
	}
	edges, _, err := ledger.EdgesWithDeletedChildren()
	if err != nil {
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
	}
	matches := make([]RlmLedgerEdge, 0, 1)
	for _, edge := range edges {
		if edge.Deleted == nil && LedgerEdgeMatches(LedgerChildEdge{Name: edge.Name, ChildID: edge.ChildID, Child: edge.Child}, selector) {
			matches = append(matches, edge)
		}
	}
	switch len(matches) {
	case 0:
		return WakeOutcome{Kind: WakeOutcomeUnknown}
	case 1:
		edge := matches[0]
		cwd, depth := "/", edge.Depth
		if info, ok := ReadSessionInfo(edge.Child); ok {
			cwd, depth = info.Cwd, info.RLMDepth
		}
		payload, err := json.Marshal(map[string]any{
			"sessionPath": edge.Child, "continueRecent": false, "noSession": nil,
			"name": nil, "config": map[string]any{"cwd": cwd, "rlmDepth": depth},
			"runtimeMetadata": map[string]any{"kind": "subagent", "rlmChildId": edge.ChildID},
			"lifecycle":       nil, "env": nil, "launchEnv": nil,
		})
		if err != nil {
			return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
		}
		return s.launchSavedSession(ctx, DaemonCommand{Type: "create", Payload: payload}, edge.Child)
	default:
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: fmt.Sprintf("Ambiguous session selector %q", selector)}
	}
}

func (s *Supervisor) launchSavedSession(ctx context.Context, command DaemonCommand, sessionPath string) WakeOutcome {
	guard, err := s.OpeningGuardForCreate(ctx, command)
	if err != nil {
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
	}
	launchOwnsGuard := false
	defer func() {
		if !launchOwnsGuard {
			guard.Release()
		}
	}()
	if resident := s.registry.FindBySessionFile(sessionPath); resident != nil {
		return WakeOutcome{Kind: WakeOutcomeWoken, Resident: resident}
	}
	if adopted, err := s.adoptDescriptorForSessionFile(ctx, sessionPath); err != nil {
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}
	} else if adopted != "" {
		if resident := s.registry.FindBySessionFile(sessionPath); resident != nil {
			return WakeOutcome{Kind: WakeOutcomeWoken, Resident: resident}
		}
	}
	type result struct {
		resident *ResidentWorker
		err      error
	}
	launched := make(chan result, 1)
	launchOwnsGuard = true
	go func() {
		defer guard.Release()
		resident, _, launchErr := s.launchWorker(context.WithoutCancel(ctx), &command, nil, RosterFamilySeedRegistration)
		launched <- result{resident: resident, err: launchErr}
	}()
	timer := time.NewTimer(time.Duration(RouteTimeoutMS) * time.Millisecond)
	defer timer.Stop()
	select {
	case result := <-launched:
		if result.err == nil {
			_ = s.RefreshRosterEntry(ctx, result.resident)
			return WakeOutcome{Kind: WakeOutcomeWoken, Resident: result.resident}
		}
		if resident := s.registry.FindBySessionFile(sessionPath); resident != nil {
			return WakeOutcome{Kind: WakeOutcomeWoken, Resident: resident}
		}
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: result.err.Error()}
	case <-timer.C:
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: "the revival launch exceeded the route budget; retry the command"}
	case <-ctx.Done():
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: ctx.Err().Error()}
	}
}

func unknownActiveSession(selector string) string {
	return unknownActiveSessionPrefix + " " + selector
}

func isUnknownActiveSession(text string) bool {
	return strings.HasPrefix(text, unknownActiveSessionPrefix)
}
