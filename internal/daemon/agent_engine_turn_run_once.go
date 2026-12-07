package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// ProviderBlockActions captures plugin suppression and recovery instructions.
type ProviderBlockActions struct {
	HideReply  bool    `json:"hide_reply"`
	Prompt     *string `json:"prompt,omitempty"`
	HidePrompt bool    `json:"hide_prompt"`
	ReportTo   *string `json:"report_to,omitempty"`
}

// ProviderBlockDiagnostic extracts refusal/safety kind from stream diagnostics.
func ProviderBlockDiagnostic(stopReason string, hasError bool, diagnostics []map[string]any) string {
	if stopReason != "stop" || hasError {
		return ""
	}
	for _, d := range diagnostics {
		if d["kind"] != "provider_stream_failure" {
			continue
		}
		details, _ := d["details"].(map[string]any)
		kind, _ := details["kind"].(string)
		if kind == "refusal" || kind == "safety" {
			return kind
		}
	}
	return ""
}

// ClaimProviderBlockRecovery claims at most one plugin recovery per run.
func ClaimProviderBlockRecovery(kind string, claimed *atomic.Bool) bool {
	return (kind == "refusal" || kind == "safety") && claimed.CompareAndSwap(false, true)
}

// RetryRunner retries an operation with bounded exponential delay and cancellation.
type RetryRunner struct {
	MaxAttempts  uint32
	InitialDelay time.Duration
	MaxDelay     time.Duration
}

// Run invokes attempt starting at one and returns the final value/error.
func (r RetryRunner) Run(ctx context.Context, attempt func(uint32) error, retryable func(error) bool) error {
	max := r.MaxAttempts
	if max == 0 {
		max = 1
	}
	delay := r.InitialDelay
	for n := uint32(1); ; n++ {
		err := attempt(n)
		if err == nil || n >= max || retryable == nil || !retryable(err) {
			return err
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		if r.MaxDelay > 0 && delay > r.MaxDelay/2 {
			delay = r.MaxDelay
		} else {
			delay *= 2
		}
	}
}

// SessionWireValue serializes one loop message using the daemon's persisted wire shape.
func sessionWireValue(message agent.AgentMessage) (map[string]any, error) {
	var encoded []byte
	var err error
	switch {
	case message.Assistant != nil:
		encoded, err = json.Marshal(message.Assistant)
	case message.User != nil:
		encoded, err = json.Marshal(message.User)
	case message.ToolResult != nil:
		encoded, err = json.Marshal(message.ToolResult)
	default:
		encoded, err = json.Marshal(message)
	}
	if err != nil {
		return nil, err
	}
	var value map[string]any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	value["role"] = message.RoleName()
	return value, nil
}

// AgentEventValue converts one loop event to its daemon event envelope.
func agentEventValue(event agent.AgentEvent) (EngineEvent, bool, error) {
	payload := map[string]any{}
	var kind string
	switch event.Kind {
	case "agentStart":
		kind = "agent_start"
	case "agentEnd":
		kind = "agent_end"
		messages := make([]map[string]any, 0, len(event.Messages))
		for _, message := range event.Messages {
			value, err := sessionWireValue(message)
			if err != nil {
				return EngineEvent{}, false, err
			}
			messages = append(messages, value)
		}
		payload["messages"] = messages
		if event.Aborted {
			payload["aborted"] = true
		}
	case "turnStart":
		kind = "turn_start"
	case "turnEnd":
		if event.Message == nil {
			return EngineEvent{}, false, nil
		}
		kind = "turn_end"
		message, err := sessionWireValue(*event.Message)
		if err != nil {
			return EngineEvent{}, false, err
		}
		payload["message"] = message
		results := make([]map[string]any, 0, len(event.ToolResults))
		for _, result := range event.ToolResults {
			value, err := sessionWireValue(agent.AgentMessage{ToolResult: &result})
			if err != nil {
				return EngineEvent{}, false, err
			}
			results = append(results, value)
		}
		payload["toolResults"] = results
	case "messageUpdate":
		if event.Message == nil || event.Message.Assistant == nil || event.AssistantEvent == nil {
			return EngineEvent{}, false, nil
		}
		converted := core.AssistantMessageEventJSON(*event.AssistantEvent)
		if converted == nil {
			return EngineEvent{}, false, nil
		}
		stream := map[string]any{"type": converted["type"]}
		if delta, ok := converted["delta"]; ok {
			stream["delta"] = delta
		}
		message, err := sessionWireValue(*event.Message)
		if err != nil {
			return EngineEvent{}, false, err
		}
		kind = "assistant_update"
		payload["message"] = message
		payload["streamEvent"] = stream
	case "messageStart", "messageEnd":
		kind = "message_start"
		if event.Kind == "messageEnd" {
			kind = "message_end"
		}
		if event.Message != nil {
			value, err := sessionWireValue(*event.Message)
			if err != nil {
				return EngineEvent{}, false, err
			}
			payload["message"] = value
		}
	case "toolExecutionStart", "toolExecutionUpdate", "toolExecutionProgress", "toolExecutionEnd":
		switch event.Kind {
		case "toolExecutionStart":
			kind = "tool_execution_start"
		case "toolExecutionUpdate":
			kind = "tool_execution_update"
		case "toolExecutionProgress":
			kind = "tool_execution_progress"
		case "toolExecutionEnd":
			kind = "tool_execution_end"
		}
		payload["toolCallId"] = event.ToolCallID
		payload["toolName"] = event.ToolName
		if event.Args != nil {
			payload["args"] = event.Args
		}
		if event.Result != nil {
			payload["result"] = event.Result
		}
		if event.PartialResult != nil {
			payload["partialResult"] = event.PartialResult
		}
		if event.IsError {
			payload["isError"] = true
		}
		if event.ElapsedMS != 0 {
			payload["elapsedMs"] = event.ElapsedMS
		}
	default:
		return EngineEvent{}, false, nil
	}
	value, err := EngineEventValue(kind, payload)
	return value, true, err
}

// RunOnceOptions contains the live session handles and one attempt's event hooks.
type RunOnceOptions struct {
	Loop                *agent.Agent
	Session             *core.SessionEngine
	Prompt              TurnPrompt
	FirstAttempt        bool
	Model               types.Model
	Emit                func(EngineEvent) bool
	OnAssistant         func(*agent.AssistantMessage) error
	PendingModelChanges []types.ModelChangeEntry
	Aborted             func() bool
}

// RunTurnOnce admits one prompt or continuation, forwards its events, and harvests its assistant.
func RunTurnOnce(ctx context.Context, options RunOnceOptions) (TurnOnce, error) {
	if options.Loop == nil || options.Session == nil || options.Session.Session == nil {
		return TurnOnce{}, fmt.Errorf("run once requires a live agent and session")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if isRunOnceAborted(options.Aborted) {
		return TurnOnce{Kind: TurnOnceAborted}, nil
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var ownsRun atomic.Bool
	stopAbort := context.AfterFunc(runCtx, func() {
		if ownsRun.Load() {
			options.Loop.Abort()
		}
	})
	defer stopAbort()
	watchDone := make(chan struct{})
	if options.Aborted != nil {
		go watchRunOnceAbort(runCtx, watchDone, cancel, options.Loop.Abort, &ownsRun, options.Aborted)
	}
	defer close(watchDone)

	seats, releaseSeats := acquireRunOnceSeatState(options.Loop)
	defer releaseSeats()
	leaveSeat := seats.enter()
	defer leaveSeat()

	var parked atomic.Bool
	var assistantMu sync.Mutex
	var assistant *agent.AssistantMessage
	var emitRejected atomic.Bool
	listener := &RunOnceEventListener{
		Loop: options.Loop, Session: options.Session.Session, Model: options.Model,
		Emit: options.Emit, Parked: &parked, PendingModelChanges: append([]types.ModelChangeEntry(nil), options.PendingModelChanges...),
		OnAssistant: func(message *agent.AssistantMessage) error {
			if message != nil {
				copy := *message
				assistantMu.Lock()
				assistant = &copy
				assistantMu.Unlock()
			}
			if options.OnAssistant != nil {
				return options.OnAssistant(message)
			}
			return nil
		},
	}
	subscription := options.Loop.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
		if isRunOnceAborted(options.Aborted) {
			cancel()
			if ownsRun.Load() {
				options.Loop.Abort()
			}
			return nil
		}
		if err := listener.Handle(event); err != nil {
			emitRejected.Store(true)
			cancel()
			if ownsRun.Load() {
				options.Loop.Abort()
			}
			return err
		}
		return nil
	})
	defer subscription.Unsubscribe()

	var outcome core.PromptOutcome
	var err error
	if options.FirstAttempt {
		ownsRun.Store(!options.Loop.State().IsStreaming && !options.Loop.HasActiveRun())
		outcome, err = admitRunOncePrompt(runCtx, options.Session, options.Loop, options.Prompt)
		if outcome.Kind == core.PromptOutcomeQueued {
			ownsRun.Store(false)
		}
	} else {
		ownsRun.Store(!options.Loop.State().IsStreaming && !options.Loop.HasActiveRun())
		err = options.Loop.ContinueRun(runCtx)
		if isBusyContinue(err) {
			ownsRun.Store(false)
		}
	}
	if err != nil {
		if emitRejected.Load() {
			return TurnOnce{Kind: TurnOnceAborted}, nil
		}
		if isRunOnceAborted(options.Aborted) || runCtx.Err() != nil {
			return TurnOnce{Kind: TurnOnceAborted}, nil
		}
		if isNothingToContinue(err) {
			return TurnOnce{Kind: TurnOnceNone}, nil
		}
		return TurnOnce{}, err
	}
	if runCtx.Err() != nil || isRunOnceAborted(options.Aborted) {
		return TurnOnce{Kind: TurnOnceAborted}, nil
	}
	if options.FirstAttempt && outcome.Kind == core.PromptOutcomeQueued {
		assistantMu.Lock()
		assistant = nil
		assistantMu.Unlock()
		kind, drainErr := drainRunOnceQueuedDelivery(runCtx, options.Loop, seats, &parked, &ownsRun, options.Aborted)
		if drainErr != nil {
			if runCtx.Err() != nil || isRunOnceAborted(options.Aborted) {
				return TurnOnce{Kind: TurnOnceAborted}, nil
			}
			return TurnOnce{}, drainErr
		}
		if kind != TurnOnceMessage {
			return TurnOnce{Kind: kind}, nil
		}
	}

	assistantMu.Lock()
	harvested := assistant
	assistantMu.Unlock()
	if harvested == nil {
		return TurnOnce{Kind: TurnOnceNone}, nil
	}
	return TurnOnce{Kind: TurnOnceMessage, Assistant: harvested}, nil
}

func admitRunOncePrompt(ctx context.Context, session *core.SessionEngine, loop *agent.Agent, prompt TurnPrompt) (core.PromptOutcome, error) {
	switch prompt.Kind {
	case TurnPromptUser:
		batch := make([]core.PromptBatchRow, 0, len(prompt.Batch))
		for _, row := range prompt.Batch {
			images, err := decodeRunOnceImages(row.Images)
			if err != nil {
				return core.PromptOutcome{}, err
			}
			batch = append(batch, core.PromptBatchRow{Text: row.Text, Images: images})
		}
		behavior := core.StreamingSteer
		options := core.PromptOptions{Batch: batch, StreamingBehavior: &behavior}
		if len(prompt.Images) != 0 {
			// The image-bearing session API predates SessionEngine.Prompt's context wrapper.
			// RunTurnOnce binds cancellation to Agent.Abort for this call.
			return session.Session.PromptWithImages(ctx, prompt.Text, prompt.Images, options)
		}
		return session.Prompt(ctx, prompt.Text, options)
	case TurnPromptInjected:
		if prompt.Message == nil {
			return core.PromptOutcome{}, fmt.Errorf("injected turn prompt is missing its custom message")
		}
		return session.Session.PromptInjectedMessageWithBehavior(ctx, prompt.Message, prompt.Behavior)
	default:
		return core.PromptOutcome{}, fmt.Errorf("unknown turn prompt kind %d", prompt.Kind)
	}
}

func decodeRunOnceImages(raw []json.RawMessage) ([]agent.ImageContent, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var images []agent.ImageContent
	if err := json.Unmarshal(encoded, &images); err != nil {
		return nil, err
	}
	return images, nil
}

func drainRunOnceQueuedDelivery(ctx context.Context, loop *agent.Agent, seats *runOnceSeatState, parked *atomic.Bool, ownsRun *atomic.Bool, aborted func() bool) (TurnOnceKind, error) {
	setParked := func(value bool) {
		if value {
			if parked.CompareAndSwap(false, true) {
				seats.setParked(true)
			}
		} else if parked.CompareAndSwap(true, false) {
			seats.setParked(false)
		}
	}
	setParked(true)
	defer setParked(false)
	for {
		if isRunOnceAborted(aborted) {
			return TurnOnceAborted, nil
		}
		if err := loop.WaitForIdle(ctx); err != nil {
			return TurnOnceAborted, nil
		}
		if isRunOnceAborted(aborted) {
			return TurnOnceAborted, nil
		}
		if !loop.HasQueuedMessages() {
			return TurnOnceQueued, nil
		}
		if err := seats.waitUntilOnlyParked(ctx); err != nil {
			return TurnOnceAborted, nil
		}
		if isRunOnceAborted(aborted) {
			return TurnOnceAborted, nil
		}
		if !loop.HasQueuedMessages() {
			return TurnOnceQueued, nil
		}
		setParked(false)
		ownsRun.Store(!loop.State().IsStreaming && !loop.HasActiveRun())
		err := loop.ContinueRun(ctx)
		if isRunOnceAborted(aborted) || ctx.Err() != nil {
			if ownsRun.Load() && !isBusyContinue(err) {
				loop.Abort()
				// Keep the listener attached until the canceled delivery settles.
				_ = loop.WaitForIdle(context.WithoutCancel(ctx))
			}
			ownsRun.Store(false)
			return TurnOnceAborted, nil
		}
		if err == nil {
			return TurnOnceMessage, nil
		}
		ownsRun.Store(false)
		if isNothingToContinue(err) {
			return TurnOnceQueued, nil
		}
		if isBusyContinue(err) {
			setParked(true)
			continue
		}
		return TurnOnceNone, err
	}
}

func isRunOnceAborted(aborted func() bool) bool {
	return aborted != nil && aborted()
}

func isNothingToContinue(err error) bool {
	var continuation *agent.AgentContinueError
	return errors.As(err, &continuation) && continuation.Code == agent.AgentContinueNothingToContinue
}

func isBusyContinue(err error) bool {
	var continuation *agent.AgentContinueError
	return errors.As(err, &continuation) && continuation.Code == agent.AgentContinueBusy
}

func watchRunOnceAbort(ctx context.Context, done <-chan struct{}, cancel context.CancelFunc, abort func(), ownsRun *atomic.Bool, check func() bool) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if check() {
			cancel()
			if ownsRun.Load() {
				abort()
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
		}
	}
}
