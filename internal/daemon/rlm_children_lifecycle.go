package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
)

// LastAssistantTextFromFile returns the newest non-empty assistant message text.
func LastAssistantTextFromFile(sessionFile string) string {
	store, err := core.DefaultTranscripts()
	if err != nil {
		return ""
	}
	return lastAssistantText(store, sessionFile)
}

func lastAssistantText(store *core.Transcripts, ref string) string {
	lines, _, err := store.Lines(context.Background(), core.SessionIDFromRef(ref), 0)
	if err != nil {
		return ""
	}
	var last string
	for _, line := range lines {
		row := rawObject([]byte(line))
		if rawStringValue(row["type"]) == "message" {
			message := rawObject(row["message"])
			if rawStringValue(message["role"]) == "assistant" {
				if text := ContentToText(message["content"]); text != "" {
					last = text
				}
			}
		}
	}
	return last
}

func lastAssistantTextFromFile(home, ref string) *string {
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		return nil
	}
	text := lastAssistantText(store, ref)
	if text == "" {
		return nil
	}
	return &text
}

func finalTurnErrorFromFile(home, ref string) *string {
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		return nil
	}
	lines, _, err := store.Lines(context.Background(), core.SessionIDFromRef(ref), 0)
	if err != nil {
		return nil
	}
	for i := len(lines) - 1; i >= 0; i-- {
		var row map[string]any
		if json.Unmarshal([]byte(lines[i]), &row) != nil {
			continue
		}
		switch row["type"] {
		case "custom_message":
			kind, _ := row["customType"].(string)
			if kind == "agent_message" {
				return nil
			}
			if kind != "provider_retry_outcome" {
				continue
			}
			details, _ := row["details"].(map[string]any)
			if details["success"] != false {
				continue
			}
			if text, ok := row["content"].(string); ok {
				return &text
			}
		case "message":
			m, _ := row["message"].(map[string]any)
			if m["role"] != "assistant" || m["stopReason"] != "error" {
				return nil
			}
			e, _ := m["errorMessage"].(string)
			if strings.TrimSpace(e) == "" {
				e = "The final model call failed"
			}
			text := "Error: " + e
			return &text
		}
	}
	return nil
}

type createdChild struct {
	activeSessionID                     string
	sessionID, sessionFile, sessionName *string
	sessionDir                          string
	summaryRLMDepth                     *uint64
}

func (s *SupervisorChildSessions) createChild(ctx context.Context, childID string, name, prompt *string, depth uint32, model string, thinking *string, cwd, sessionDir string, sessionPath, spawnedByRequestID *string, runtimeMetadata map[string]any, identity ParentIdentity, launchEnv map[string]string) (createdChild, error) {
	config := map[string]any{"cwd": cwd, "sessionDir": sessionDir, "rlmDepth": depth, "rlmMaxDepth": identity.RLMMaxDepth}
	if a, b, ok := strings.Cut(model, "/"); ok {
		config["provider"] = a
		config["model"] = b
	} else {
		config["model"] = model
	}
	if thinking != nil {
		config["thinking"] = *thinking
	}
	if identity.SessionFile != nil {
		config["parentSessionPath"] = *identity.SessionFile
	}
	if spawnedByRequestID != nil {
		config["spawnedByRequestId"] = *spawnedByRequestID
	}
	if identity.ChildScript != nil {
		config["script"] = *identity.ChildScript
		config["childScript"] = *identity.ChildScript
	}
	if runtimeMetadata != nil {
		if identity.SessionID != nil {
			runtimeMetadata["parentSessionId"] = *identity.SessionID
		}
		if identity.SessionFile != nil {
			runtimeMetadata["parentSessionFile"] = *identity.SessionFile
		}
		if prompt != nil && len(*prompt) <= rlmChildRuntimePromptMax {
			runtimeMetadata["prompt"] = *prompt
		}
		if a, b, ok := strings.Cut(model, "/"); ok {
			runtimeMetadata["model"] = map[string]any{"provider": a, "modelId": b}
		}
	}
	payload := map[string]any{"sessionPath": sessionPath, "name": name, "config": config, "runtimeMetadata": runtimeMetadata, "lifecycle": "resident", "launchEnv": launchEnv}
	raw, err := json.Marshal(payload)
	if err != nil {
		return createdChild{}, err
	}
	result, err := s.CommandContext(ctx, DaemonCommand{Type: "create", Payload: raw}, rlmChildCreateTimeout)
	if err != nil {
		return createdChild{}, fmt.Errorf("spawn RLM child session %s: %w", childID, err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		return createdChild{}, err
	}
	var summary map[string]any
	if err = json.Unmarshal(data, &summary); err != nil {
		return createdChild{}, err
	}
	active, _ := summary["activeSessionId"].(string)
	if active == "" {
		active, _ = summary["id"].(string)
	}
	if active == "" {
		return createdChild{}, fmt.Errorf("supervisor returned a session summary without an id")
	}
	str := func(key string) *string {
		v, ok := summary[key].(string)
		if !ok {
			return nil
		}
		return &v
	}
	var rd *uint64
	if v, ok := summary["rlmDepth"].(float64); ok && v >= 0 {
		n := uint64(v)
		rd = &n
	}
	return createdChild{activeSessionID: active, sessionID: str("sessionId"), sessionFile: str("sessionFile"), sessionName: str("sessionName"), sessionDir: sessionDir, summaryRLMDepth: rd}, nil
}

func (s *SupervisorChildSessions) launchChild(ctx context.Context, childID string, name string, prompt string, depth uint32, model string, thinking *string, cwd, sessionDir string, runtimeMetadata map[string]any, identity ParentIdentity, launchEnv map[string]string) (createdChild, error) {
	c, err := s.createChild(ctx, childID, &name, nil, depth, model, thinking, cwd, sessionDir, nil, nil, runtimeMetadata, identity, launchEnv)
	if err != nil {
		return createdChild{}, err
	}
	if err = s.promptChild(ctx, c.activeSessionID, prompt, nil); err != nil {
		_ = s.killChild(ctx, c.activeSessionID, ChildCloseKilled)
		return createdChild{}, err
	}
	return c, nil
}

func (s *SupervisorChildSessions) promptChild(ctx context.Context, activeID, prompt string, spawnedByRequestID *string) error {
	makeCommand := func(selector string) ([]byte, error) {
		command := map[string]any{"activeSessionId": selector, "message": prompt, "source": "rpc"}
		if spawnedByRequestID != nil {
			var custom any
			if err := json.Unmarshal([]byte(*spawnedByRequestID), &custom); err != nil {
				return nil, fmt.Errorf("decode spawned task row: %w", err)
			}
			command["customMessage"] = custom
		}
		return json.Marshal(command)
	}
	payload, err := makeCommand(activeID)
	if err != nil {
		return err
	}
	_, err = s.CommandContext(ctx, DaemonCommand{Type: "prompt", Payload: payload}, rlmChildPromptTimeout)
	if err == nil || !IsUnknownActiveSession(err.Error()) {
		return err
	}
	r := s.Find(activeID)
	if r == nil {
		return err
	}
	selector := r.DurableSelector()
	payload, marshalErr := makeCommand(selector)
	if marshalErr != nil {
		return marshalErr
	}
	_, retryErr := s.CommandContext(ctx, DaemonCommand{Type: "prompt", Payload: payload}, rlmChildPromptTimeout)
	if retryErr != nil {
		return fmt.Errorf("prompt RLM child session %s (woken by %s): %w", activeID, selector, retryErr)
	}
	return nil
}

func (s *SupervisorChildSessions) killChild(ctx context.Context, activeID string, reason ChildCloseReason) error {
	payload := map[string]any{"activeSessionId": activeID}
	if marker, ok := reason.WireMarker(); ok {
		payload["rlmCloseReason"] = marker
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = s.CommandContext(ctx, DaemonCommand{Type: "kill", Payload: raw}, rlmChildKillTimeout)
	return err
}

const (
	rlmChildCreateTimeout    = 120 * time.Second
	rlmChildPromptTimeout    = 30 * time.Second
	rlmChildStateTimeout     = 30 * time.Second
	rlmChildKillTimeout      = 30 * time.Second
	rlmChildNoticeTimeout    = 30 * time.Second
	rlmChildIdleWaitGrace    = 5 * time.Second
	rlmChildWatchSlice       = 60 * time.Second
	rlmChildWatchInterval    = 2 * time.Second
	rlmChildSettleGrace      = 250 * time.Millisecond
	rlmChildMaxUnreachable   = 150
	rlmChildRuntimePromptMax = 4096
)

func (s *SupervisorChildSessions) childState(ctx context.Context, activeID string) (map[string]any, error) {
	raw, err := json.Marshal(map[string]any{"activeSessionId": activeID})
	if err != nil {
		return nil, err
	}
	v, err := s.CommandContext(ctx, DaemonCommand{Type: "get_state", Payload: raw}, rlmChildStateTimeout)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var state map[string]any
	err = json.Unmarshal(b, &state)
	return state, err
}
func childBusyFlags(state map[string]any) bool {
	if state["isStreaming"] == true || state["hasRunningSubagents"] == true {
		return true
	}
	a, _ := state["sessionActions"].(map[string]any)
	n, _ := a["queuedCount"].(float64)
	return n > 0
}
func (s *SupervisorChildSessions) childBusy(ctx context.Context, activeID string) (bool, error) {
	v, e := s.childState(ctx, activeID)
	if e != nil {
		return false, e
	}
	return childBusyFlags(v), nil
}
func (s *SupervisorChildSessions) childAnswerRaw(ctx context.Context, activeID string) (*string, error) {
	raw, _ := json.Marshal(map[string]any{"activeSessionId": activeID})
	v, e := s.CommandContext(ctx, DaemonCommand{Type: "get_last_assistant_text", Payload: raw}, rlmChildStateTimeout)
	if e != nil {
		return nil, e
	}
	m, _ := v.(map[string]any)
	text, _ := m["text"].(string)
	if text == "" {
		return nil, nil
	}
	return &text, nil
}
func (s *SupervisorChildSessions) waitForChild(ctx context.Context, activeID string, budget time.Duration) {
	if budget <= 0 {
		return
	}
	raw, _ := json.Marshal(map[string]any{"activeSessionId": activeID, "waitForRlmQuiescence": true})
	_, _ = s.CommandContext(ctx, DaemonCommand{Type: "wait_for_idle", Payload: raw}, budget+rlmChildIdleWaitGrace)
}
func childFollowUpEligible(r *ChildRecord) bool {
	if r == nil || !r.State.FunnelFired() {
		return false
	}
	v, ok := r.State.Verdict()
	return ok && (v.Kind == "done" || v.Kind == "error")
}

func (s *SupervisorChildSessions) refreshRecord(ctx context.Context, childID string) bool {
	r := s.Find(childID)
	if r == nil || !r.promptAdmitted {
		return false
	}
	wasRunning := r.State.IsRunning()
	state, err := s.childState(ctx, r.ActiveSessionID)
	if err != nil {
		return false
	}
	busy := childBusyFlags(state)
	order := s.BeginObservation()
	s.ObserveLiveState(childID, state, order, childObservationDirect)
	if busy {
		r.followUpRunning = childFollowUpEligible(r)
		return true
	}
	r.followUpRunning = false
	verdict, settled := r.State.Verdict()
	recheckIdle := !r.State.FunnelFired() || settled && verdict.Kind == "cancelled"
	if recheckIdle {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(rlmChildSettleGrace):
		}
		if again, e := s.childBusy(ctx, r.ActiveSessionID); e == nil && again {
			r.followUpRunning = childFollowUpEligible(r)
			return true
		}
	}
	answer, _ := s.childAnswerRaw(ctx, r.ActiveSessionID)
	if answer == nil && r.SessionFile != nil {
		answer = lastAssistantTextFromFile(s.agentDir, *r.SessionFile)
	}
	if answer != nil && (!r.answerCaptured || r.AnswerPreview == nil) {
		preview := CompactRLMText(*answer)
		r.AnswerPreview = &preview
		capped := CapText(*answer, AnswerTextMaxChars)
		r.answerText = &capped
		r.answerCaptured = true
	}
	var finalErr *string
	if r.SessionFile != nil && wasRunning {
		finalErr = finalTurnErrorFromFile(s.agentDir, *r.SessionFile)
	}
	if finalErr != nil {
		compacted := CompactRLMText(*finalErr)
		finalErr = &compacted
	}
	r.State.Apply(RunEvent{Kind: "idle_read", FinalTurnError: finalErr})
	r.followUpRunning = childFollowUpEligible(r) && r.State.IsRunning()
	return false
}
func (s *SupervisorChildSessions) watchChildSettle(ctx context.Context, childID string) {
	ticker := time.NewTicker(rlmChildWatchInterval)
	defer ticker.Stop()
	unreachable := 0
	for {
		r := s.Find(childID)
		if r == nil || r.Retirement.ClosedByParent() {
			return
		}
		s.emitChildUsage(r, false)
		s.waitForChild(ctx, r.ActiveSessionID, rlmChildWatchSlice)
		busy := s.refreshRecord(ctx, childID)
		r = s.Find(childID)
		if r == nil {
			return
		}
		if !r.State.IsRunning() {
			if r.Retirement.Retiring() {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					continue
				}
			}
			if busy {
				continue
			}
			s.emitChildUsage(r, true)
			if v, ok := r.State.Verdict(); ok && (v.Kind == "done" || v.Kind == "error") {
				s.recordChildReturn(r)
			}
			s.EmitChildUpdate(childID)
			s.completeChildDisplay(r)
			if !s.deliverSettleNotice(r) {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					continue
				}
			}
			s.SettleChild(childID)
			return
		}
		if busy {
			unreachable = 0
		} else if _, err := s.childBusy(ctx, r.ActiveSessionID); err != nil {
			unreachable++
			if unknownSession(err) || unreachable >= rlmChildMaxUnreachable {
				s.emitChildUsage(r, true)
				if s.settleFailed(childID, "Child worker unreachable") {
					return
				}
				r = s.Find(childID)
				if r == nil || r.Retirement.ClosedByParent() || r.State.IsRunning() {
					return
				}
				unreachable = 0
				continue
			}
		} else {
			unreachable = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *SupervisorChildSessions) recordChildReturn(r *ChildRecord) {
	if r == nil || r.SessionID == nil || r.Retirement.Retiring() {
		return
	}
	v, ok := r.State.Verdict()
	if !ok || v.Kind != "done" && v.Kind != "error" {
		return
	}
	recorder := s.SemanticEdges()
	if recorder == nil {
		return
	}
	path := core.SemanticEdgeLedgerPath(&r.SessionDir, nil)
	if path == nil {
		return
	}
	last := recorder.LastCommittedRequestID(*path)
	recorder.RecordChildReturned(*r.SessionID, last)
}

func (s *SupervisorChildSessions) recordChildCancelled(r *ChildRecord, reason core.ChildCancelledReason) {
	if r == nil || r.SessionID == nil {
		return
	}
	if rec := s.SemanticEdges(); rec != nil {
		rec.RecordChildCancelled(*r.SessionID, reason)
	}
}
func (s *SupervisorChildSessions) emitChildUsage(r *ChildRecord, final bool) {
	if r == nil || r.SessionFile == nil {
		return
	}
	sink := s.UsageSink()
	if sink == nil {
		return
	}
	attempts := 1
	if final {
		attempts = 2
	}
	for attempt := 0; attempt < attempts; attempt++ {
		rows, err := readChildUsageRows(*r.SessionFile)
		if err != nil {
			return
		}
		reportID := uuid.NewString()
		if s.ObserveChildUsage(r.ChildID, rows, sink, reportID) {
			return
		}
	}
}

func (s *SupervisorChildSessions) settleFailed(childID, failure string) bool {
	r := s.Find(childID)
	if r == nil {
		return false
	}
	var exitText *string
	if !(r.answerCaptured && r.AnswerPreview != nil) {
		exitText, _ = s.childAnswerRaw(context.Background(), r.ActiveSessionID)
		if exitText == nil && r.SessionFile != nil {
			exitText = lastAssistantTextFromFile(s.agentDir, *r.SessionFile)
		}
	}
	if r.Retirement.ClosedByParent() || r.noticeDelivered || !r.State.IsRunning() {
		return false
	}
	if exitText != nil && (!r.answerCaptured || r.AnswerPreview == nil) {
		preview := CompactRLMText(*exitText)
		r.AnswerPreview = &preview
		capped := CapText(*exitText, AnswerTextMaxChars)
		r.answerText = &capped
		r.answerCaptured = true
	}
	r.State.Apply(RunEvent{Kind: "failed", Error: failure})
	s.emitChildUsage(r, true)
	s.EmitChildUpdate(childID)
	s.recordChildReturn(r)
	msg := core.CreateRlmChildFailureMessage(r.ChildID, r.SessionName, failure, uint64(time.Now().UnixMilli()))
	if !s.deliverTerminalNotice(r, msg) {
		return false
	}
	r.noticeDelivered = true
	s.SettleChild(childID)
	return true
}

func (s *SupervisorChildSessions) completeChildDisplay(r *ChildRecord) {
	if r == nil {
		return
	}
	v, ok := r.State.Verdict()
	if !ok || v.Kind != "done" {
		return
	}
	entry := ReadRLMSubagentDisplay(s.agentDir, r.SessionDir)
	if entry == nil || entry.ChildID != r.ChildID || entry.Status != "running" {
		return
	}
	entry.Status = "completed"
	if _, err := WriteRLMSubagentDisplay(s.agentDir, *entry); err != nil {
		fmt.Fprintf(os.Stderr, "bh-daemon: RLM child display completion failed: %v\n", err)
	}
}

func (s *SupervisorChildSessions) deliverSettleNotice(r *ChildRecord) bool {
	s.mu.Lock()
	if r == nil || s.records[r.ChildID] != r || r.noticeDelivered {
		s.mu.Unlock()
		return true
	}
	verdict, hasVerdict := r.State.Verdict()
	if r.repliedSinceTask && (!hasVerdict || verdict.Kind != "error") {
		s.mu.Unlock()
		return true
	}
	record := *r
	s.mu.Unlock()
	var message types.CustomMessage
	if verdict, ok := record.State.Verdict(); ok && verdict.Kind == "error" && verdict.Text != nil {
		message = core.CreateRlmChildFailureMessage(record.ChildID, record.SessionName, *verdict.Text, uint64(time.Now().UnixMilli()))
	} else {
		message = core.CreateRlmChildTerminalNotice(core.RlmChildTerminalNotice{Kind: core.RlmChildCompletedWithoutReply, ChildID: record.ChildID, SessionName: record.SessionName, LastAssistantTextPreview: record.AnswerPreview}, uint64(time.Now().UnixMilli()))
		answer := record.answerText
		if record.SessionFile != nil {
			if full := lastAssistantTextFromFile(s.agentDir, *record.SessionFile); full != nil {
				answer = full
			}
		}
		if answer != nil {
			message.Content = types.UserContent{Text: fmt.Sprintf("[child-exited: no-reply child:%s]\n\nLast assistant text: %s", core.SanitizeMessageHeaderValue(record.SessionName), *answer)}
		}
	}
	if s.deliverTerminalNotice(&record, message) {
		s.mu.Lock()
		if s.records[record.ChildID] == r {
			r.noticeDelivered = true
		}
		s.mu.Unlock()
		return true
	}
	return false
}

func (s *SupervisorChildSessions) deliverTerminalNotice(r *ChildRecord, message types.CustomMessage) bool {
	if r == nil || r.factory {
		return true
	}
	content := types.UserContentText(message.Content)
	if content == "" {
		return false
	}
	var details any
	if raw, ok := message.Rest.Values["details"]; ok {
		_ = json.Unmarshal(raw, &details)
	}
	custom := map[string]any{"role": "custom", "customType": message.CustomType, "content": content, "display": message.Display, "timestamp": message.Timestamp}
	if details != nil {
		custom["details"] = details
	}
	nonce := MintChildStatusNoticeCapability()
	payload, _ := json.Marshal(map[string]any{"activeSessionId": s.parentActiveSessionID, "message": content, "customMessage": custom, "rlmNoticeNonce": nonce})
	if _, err := s.Command(DaemonCommand{Type: "follow_up", Payload: payload}, rlmChildNoticeTimeout); err != nil {
		fmt.Fprintf(os.Stderr, "bh-daemon: RLM child terminal notice was not delivered to the parent session: %v\n", err)
		return false
	}
	return true
}
