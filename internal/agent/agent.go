package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

type QueueMode uint8

const (
	QueueAll QueueMode = iota
	QueueOneAtATime
)

type AgentContinueErrorCode string

const (
	AgentContinueBusy              AgentContinueErrorCode = "busy"
	AgentContinueNothingToContinue AgentContinueErrorCode = "nothing-to-continue"
)

type AgentContinueError struct {
	Code    AgentContinueErrorCode
	Message string
}

func (e *AgentContinueError) Error() string { return e.Message }
func BusyContinueError(message string) *AgentContinueError {
	return &AgentContinueError{AgentContinueBusy, message}
}

type AgentModelOverride struct {
	Model         Model
	ThinkingLevel ThinkingLevel
}
type turnModelKey struct{}

// WithTurnModel selects a model for this run without changing the session model.
func WithTurnModel(ctx context.Context, override AgentModelOverride) context.Context {
	return context.WithValue(ctx, turnModelKey{}, override)
}

func (a *Agent) effectiveTurnModel(ctx context.Context) AgentModelOverride {
	if ctx != nil {
		if override, ok := ctx.Value(turnModelKey{}).(AgentModelOverride); ok {
			return override
		}
	}
	if a.override != nil {
		return *a.override
	}
	return AgentModelOverride{Model: a.state.Model, ThinkingLevel: a.state.ThinkingLevel}
}

type AgentStateSnapshot struct {
	SystemPrompt     string
	Model            Model
	ThinkingLevel    ThinkingLevel
	Tools            []AgentTool
	Messages         []AgentMessage
	IsStreaming      bool
	StreamingMessage *AgentMessage
	PendingToolCalls map[string]struct{}
	ErrorMessage     *string
}
type AgentInitialState struct {
	SystemPrompt  *string
	Model         *Model
	ThinkingLevel *ThinkingLevel
	Tools         []AgentTool
	Messages      []AgentMessage
}
type MessageHistoryChangedFn func([]AgentMessage)
type MessageEndTransformFn func(AgentMessage) AgentMessage
type AgentOptions struct {
	InitialState            AgentInitialState
	ConvertToLlm            ConvertToLlmFn
	TransformContext        TransformContextFn
	StreamFn                StreamFn
	GetApiKey               GetApiKeyFn
	BeforeToolCall          BeforeToolCallFn
	AfterToolCall           AfterToolCallFn
	ShouldStopAfterTurn     ShouldStopAfterTurnFn
	ShouldStopBeforeTurn    ShouldStopBeforeTurnFn
	GetContinuationMessages GetContinuationMessagesFn
	ToolResultLanding       ToolResultLandingFn
	MessageHistoryChanged   MessageHistoryChangedFn
	SteeringMode            *QueueMode
	FollowUpMode            *QueueMode
	SessionID               *string
	Transport               *Transport
	ServiceTier             *ServiceTier
	ToolExecution           *ToolExecutionMode
	ToolProgress            *ToolProgressCadence
}
type AgentMessageBatch struct{ Messages []AgentMessage }

func SingleAgentMessage(m AgentMessage) AgentMessageBatch {
	return AgentMessageBatch{Messages: []AgentMessage{m}}
}
func BatchAgentMessages(m []AgentMessage) AgentMessageBatch {
	return AgentMessageBatch{Messages: append([]AgentMessage(nil), m...)}
}

type AgentPromptInput struct {
	Messages []AgentMessage
	Text     *string
	Images   []ImageContent
}

func PromptText(text string) AgentPromptInput { return AgentPromptInput{Text: &text} }

type AgentEventListener func(AgentEvent, AbortSignal) error
type Subscription struct {
	agent *Agent
	id    uint64
	once  sync.Once
}

func (s *Subscription) Unsubscribe() {
	if s == nil || s.agent == nil {
		return
	}
	s.once.Do(func() { s.agent.Unsubscribe(s.id) })
}

type queuedMessages struct {
	mode    QueueMode
	batches [][]AgentMessage
}

func (q *queuedMessages) enqueue(b AgentMessageBatch) {
	if len(b.Messages) > 0 {
		q.batches = append(q.batches, append([]AgentMessage(nil), b.Messages...))
	}
}
func (q *queuedMessages) drain() []AgentMessage {
	if q.mode == QueueAll {
		var all []AgentMessage
		for _, b := range q.batches {
			all = append(all, b...)
		}
		q.batches = nil
		return all
	}
	if len(q.batches) == 0 {
		return nil
	}
	first := q.batches[0]
	q.batches = q.batches[1:]
	return first
}
func (q *queuedMessages) remove(pred func(AgentMessage) bool) []AgentMessage {
	var removed []AgentMessage
	var batches [][]AgentMessage
	for _, batch := range q.batches {
		drop := false
		for _, m := range batch {
			if pred(m) {
				drop = true
				break
			}
		}
		if drop {
			removed = append(removed, batch...)
		} else {
			batches = append(batches, batch)
		}
	}
	q.batches = batches
	return removed
}
func (q *queuedMessages) clear() { q.batches = nil }

type listenerEntry struct {
	id uint64
	fn AgentEventListener
}
type agentRun struct {
	controller *AbortController
	done       chan struct{}
	model      Model
	err        error
}
type Agent struct {
	mu                  sync.Mutex
	eventMu             sync.Mutex
	state               AgentStateSnapshot
	listeners           []listenerEntry
	nextListener        uint64
	steering, followUp  queuedMessages
	run                 *agentRun
	admission           sync.Mutex
	override            *AgentModelOverride
	options             AgentOptions
	continuation        GetContinuationMessagesFn
	messageEndTransform MessageEndTransformFn
}

func NewAgent(options AgentOptions) *Agent {
	s := AgentStateSnapshot{Model: UnknownModel(), ThinkingLevel: ThinkingOff, PendingToolCalls: map[string]struct{}{}}
	if options.InitialState.SystemPrompt != nil {
		s.SystemPrompt = *options.InitialState.SystemPrompt
	}
	if options.InitialState.Model != nil {
		s.Model = *options.InitialState.Model
	}
	if options.InitialState.ThinkingLevel != nil {
		s.ThinkingLevel = *options.InitialState.ThinkingLevel
	}
	s.Tools = append([]AgentTool(nil), options.InitialState.Tools...)
	s.Messages = append([]AgentMessage(nil), options.InitialState.Messages...)
	sm, fm := QueueOneAtATime, QueueOneAtATime
	if options.SteeringMode != nil {
		sm = *options.SteeringMode
	}
	if options.FollowUpMode != nil {
		fm = *options.FollowUpMode
	}
	if options.ConvertToLlm == nil {
		options.ConvertToLlm = DefaultConvertToLlm()
	}
	if options.ToolExecution == nil {
		v := ToolExecutionParallel
		options.ToolExecution = &v
	}
	if options.ToolProgress == nil {
		v := DefaultToolProgressCadence()
		options.ToolProgress = &v
	}
	a := &Agent{state: s, listeners: []listenerEntry{}, steering: queuedMessages{mode: sm}, followUp: queuedMessages{mode: fm}, options: options, continuation: options.GetContinuationMessages}
	if options.MessageHistoryChanged != nil {
		options.MessageHistoryChanged(append([]AgentMessage(nil), s.Messages...))
	}
	return a
}
func cloneSnapshot(s AgentStateSnapshot) AgentStateSnapshot {
	s.Tools = append([]AgentTool(nil), s.Tools...)
	s.Messages = append([]AgentMessage(nil), s.Messages...)
	p := make(map[string]struct{}, len(s.PendingToolCalls))
	for k := range s.PendingToolCalls {
		p[k] = struct{}{}
	}
	s.PendingToolCalls = p
	return s
}
func (a *Agent) State() AgentStateSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return cloneSnapshot(a.state)
}
func (a *Agent) SessionID() *string       { return a.options.SessionID }
func (a *Agent) SetSystemPrompt(v string) { a.mu.Lock(); a.state.SystemPrompt = v; a.mu.Unlock() }
func (a *Agent) SetModel(v Model)         { a.mu.Lock(); a.state.Model = v; a.mu.Unlock() }
func (a *Agent) SetThinkingLevel(v ThinkingLevel) {
	a.mu.Lock()
	a.state.ThinkingLevel = v
	a.mu.Unlock()
}
func (a *Agent) SetModelAndThinkingLevel(m Model, t ThinkingLevel) {
	a.mu.Lock()
	a.state.Model = m
	a.state.ThinkingLevel = t
	a.mu.Unlock()
}
func (a *Agent) SetServiceTier(tier *ServiceTier) {
	a.mu.Lock()
	if tier == nil {
		a.options.ServiceTier = nil
	} else {
		value := *tier
		a.options.ServiceTier = &value
	}
	a.mu.Unlock()
}
func (a *Agent) SetModelOverride(v *AgentModelOverride) {
	a.mu.Lock()
	if v == nil {
		a.override = nil
	} else {
		x := *v
		a.override = &x
	}
	a.mu.Unlock()
}
func (a *Agent) ModelOverride() *AgentModelOverride {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.override == nil {
		return nil
	}
	x := *a.override
	return &x
}
func (a *Agent) SetTools(v []AgentTool) {
	a.mu.Lock()
	a.state.Tools = append([]AgentTool(nil), v...)
	a.mu.Unlock()
}
func (a *Agent) notifyHistoryLocked() {
	if a.options.MessageHistoryChanged != nil {
		a.options.MessageHistoryChanged(append([]AgentMessage(nil), a.state.Messages...))
	}
}
func (a *Agent) SetMessages(v []AgentMessage) {
	a.mu.Lock()
	a.state.Messages = append([]AgentMessage(nil), v...)
	a.notifyHistoryLocked()
	a.mu.Unlock()
}
func (a *Agent) AppendMessages(v []AgentMessage) {
	if len(v) == 0 {
		return
	}
	a.mu.Lock()
	a.state.Messages = append(a.state.Messages, v...)
	a.notifyHistoryLocked()
	a.mu.Unlock()
}
func (a *Agent) MutateMessages(fn func(*[]AgentMessage)) {
	a.mu.Lock()
	fn(&a.state.Messages)
	a.notifyHistoryLocked()
	a.mu.Unlock()
}
func (a *Agent) Subscribe(fn AgentEventListener) *Subscription {
	a.mu.Lock()
	id := a.nextListener
	a.nextListener++
	a.listeners = append(a.listeners, listenerEntry{id, fn})
	a.mu.Unlock()
	return &Subscription{agent: a, id: id}
}
func (a *Agent) Unsubscribe(id uint64) {
	a.mu.Lock()
	for i, entry := range a.listeners {
		if entry.id == id {
			a.listeners = append(a.listeners[:i], a.listeners[i+1:]...)
			break
		}
	}
	a.mu.Unlock()
}
func (a *Agent) SetMessageEndTransform(fn MessageEndTransformFn) {
	a.mu.Lock()
	a.messageEndTransform = fn
	a.mu.Unlock()
}
func (a *Agent) SetContinuationHook(fn GetContinuationMessagesFn) {
	a.mu.Lock()
	a.continuation = fn
	a.mu.Unlock()
}
func (a *Agent) event(event AgentEvent) error {
	a.eventMu.Lock()
	defer a.eventMu.Unlock()
	a.mu.Lock()
	if event.Kind == "messageEnd" && event.Message != nil && a.messageEndTransform != nil {
		m := a.messageEndTransform(*event.Message)
		event.Message = &m
	}
	switch event.Kind {
	case "messageStart", "messageUpdate":
		if event.Message != nil {
			m := *event.Message
			a.state.StreamingMessage = &m
		}
	case "messageEnd":
		a.state.StreamingMessage = nil
		if event.Message != nil {
			a.state.Messages = append(a.state.Messages, *event.Message)
		}
	case "toolExecutionStart":
		a.state.PendingToolCalls[event.ToolCallID] = struct{}{}
	case "toolExecutionEnd":
		delete(a.state.PendingToolCalls, event.ToolCallID)
	case "agentEnd":
		a.state.StreamingMessage = nil
	case "turnEnd":
		if event.Message != nil && event.Message.Assistant != nil && event.Message.Assistant.ErrorMessage != nil {
			v := *event.Message.Assistant.ErrorMessage
			a.state.ErrorMessage = &v
		}
	}
	listeners := make([]AgentEventListener, 0, len(a.listeners))
	for _, entry := range a.listeners {
		listeners = append(listeners, entry.fn)
	}
	sig := AbortSignal{}
	if a.run != nil {
		sig = a.run.controller.Signal()
	}
	a.mu.Unlock()
	for _, fn := range listeners {
		if err := fn(event, sig); err != nil {
			return err
		}
	}
	return nil
}
func (a *Agent) SteeringMode() QueueMode      { a.mu.Lock(); defer a.mu.Unlock(); return a.steering.mode }
func (a *Agent) SetSteeringMode(m QueueMode)  { a.mu.Lock(); a.steering.mode = m; a.mu.Unlock() }
func (a *Agent) FollowUpMode() QueueMode      { a.mu.Lock(); defer a.mu.Unlock(); return a.followUp.mode }
func (a *Agent) SetFollowUpMode(m QueueMode)  { a.mu.Lock(); a.followUp.mode = m; a.mu.Unlock() }
func (a *Agent) Steer(b AgentMessageBatch)    { a.mu.Lock(); a.steering.enqueue(b); a.mu.Unlock() }
func (a *Agent) FollowUp(b AgentMessageBatch) { a.mu.Lock(); a.followUp.enqueue(b); a.mu.Unlock() }
func (a *Agent) ClearSteeringQueue()          { a.mu.Lock(); a.steering.clear(); a.mu.Unlock() }
func (a *Agent) ClearFollowUpQueue()          { a.mu.Lock(); a.followUp.clear(); a.mu.Unlock() }
func (a *Agent) SteeringPreviews() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return queuePreviews(a.steering.batches)
}
func (a *Agent) FollowUpPreviews() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return queuePreviews(a.followUp.batches)
}
func queuePreviews(batches [][]AgentMessage) []string {
	out := make([]string, 0, len(batches))
	for _, batch := range batches {
		var batchText []string
		for _, message := range batch {
			if message.User == nil {
				continue
			}
			switch content := message.User.Content.(type) {
			case string:
				if content != "" {
					batchText = append(batchText, content)
				}
			case []any:
				var parts []string
				for _, raw := range content {
					if part, ok := raw.(map[string]any); ok && part["type"] == "text" {
						switch text := part["text"].(type) {
						case string:
							parts = append(parts, text)
						case map[string]any:
							if value, ok := text["text"].(string); ok {
								parts = append(parts, value)
							}
						}
					}
				}
				if len(parts) > 0 {
					batchText = append(batchText, strings.Join(parts, " "))
				}
			case []UserPart:
				var parts []string
				for _, part := range content {
					if part.Type == "text" && part.Text != nil {
						parts = append(parts, part.Text.Text)
					}
				}
				if len(parts) > 0 {
					batchText = append(batchText, strings.Join(parts, " "))
				}
			}
		}
		out = append(out, strings.Join(batchText, " "))
	}
	return out
}
func (a *Agent) RemoveQueuedMessages(pred func(AgentMessage) bool) []AgentMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	removed := a.steering.remove(pred)
	removed = append(removed, a.followUp.remove(pred)...)
	return removed
}
func (a *Agent) HasQueuedMessages() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.steering.batches)+len(a.followUp.batches) > 0
}
func (a *Agent) HasActiveRun() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.run != nil }
func (a *Agent) Signal() *AbortSignal {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.run == nil {
		return nil
	}
	s := a.run.controller.Signal()
	return &s
}
func (a *Agent) Abort() {
	a.mu.Lock()
	r := a.run
	a.mu.Unlock()
	if r != nil {
		r.controller.Abort()
	}
}
func (a *Agent) WaitForIdle(ctx context.Context) error {
	a.mu.Lock()
	var done <-chan struct{}
	if a.run != nil {
		done = a.run.done
	}
	a.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ReserveIdle blocks new runs and waits until the active run and its listeners settle.
// The returned release closure must be called exactly once.
func (a *Agent) ReserveIdle(ctx context.Context) (func(), error) {
	for {
		a.admission.Lock()
		a.mu.Lock()
		var done <-chan struct{}
		if a.run != nil {
			done = a.run.done
		}
		a.mu.Unlock()
		if done == nil {
			var once sync.Once
			return func() { once.Do(a.admission.Unlock) }, nil
		}
		a.admission.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (a *Agent) Reset() {
	a.mu.Lock()
	a.state.Messages = nil
	a.state.IsStreaming = false
	a.state.StreamingMessage = nil
	a.state.PendingToolCalls = map[string]struct{}{}
	a.state.ErrorMessage = nil
	a.steering.clear()
	a.followUp.clear()
	a.mu.Unlock()
}
func (a *Agent) runConfig(ctx context.Context, skipPoll bool) AgentLoopConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	turn := a.effectiveTurnModel(ctx)
	cfg := NewAgentLoopConfig(turn.Model, a.options.ConvertToLlm)
	cfg.TransformContext = a.options.TransformContext
	cfg.GetApiKey = a.options.GetApiKey
	cfg.ShouldStopAfterTurn = a.options.ShouldStopAfterTurn
	cfg.ShouldStopBeforeTurn = a.options.ShouldStopBeforeTurn
	cfg.GetContinuationMessages = a.continuation
	cfg.BeforeToolCall = a.options.BeforeToolCall
	cfg.AfterToolCall = a.options.AfterToolCall
	cfg.ToolResultLanding = a.options.ToolResultLanding
	cfg.Reasoning = turn.ThinkingLevel
	cfg.SessionID = a.options.SessionID
	cfg.Transport = a.options.Transport
	cfg.ServiceTier = a.options.ServiceTier
	cfg.ToolExecution = *a.options.ToolExecution
	cfg.ToolProgress = *a.options.ToolProgress
	initialPoll := skipPoll
	cfg.GetSteeringMessages = func(context.Context) ([]AgentMessage, error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if initialPoll {
			initialPoll = false
			return []AgentMessage{}, nil
		}
		return a.steering.drain(), nil
	}
	cfg.GetFollowUpMessages = func(context.Context) ([]AgentMessage, error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.followUp.drain(), nil
	}
	return cfg
}
func (a *Agent) start(ctx context.Context, messages []AgentMessage, skipSteering bool, accepted chan<- struct{}) (*agentRun, error) {
	return a.startMode(ctx, messages, skipSteering, accepted, false)
}
func (a *Agent) startMode(ctx context.Context, messages []AgentMessage, skipSteering bool, accepted chan<- struct{}, continuation bool) (*agentRun, error) {
	a.admission.Lock()
	a.mu.Lock()
	run, err := a.claimRunLocked(ctx)
	a.mu.Unlock()
	a.admission.Unlock()
	if err != nil {
		return nil, err
	}
	if accepted != nil {
		close(accepted)
	}
	a.launchRun(ctx, run, messages, skipSteering, continuation)
	return run, nil
}
func (a *Agent) claimRunLocked(ctx context.Context) (*agentRun, error) {
	if a.run != nil {
		return nil, BusyContinueError("Agent is already processing.")
	}
	run := &agentRun{controller: NewAbortController(), done: make(chan struct{}), model: a.effectiveTurnModel(ctx).Model}
	a.run = run
	a.state.IsStreaming = true
	a.state.ErrorMessage = nil
	return run, nil
}
func (a *Agent) launchRun(ctx context.Context, run *agentRun, messages []AgentMessage, skipSteering, continuation bool) {
	go func() {
		defer func() {
			a.mu.Lock()
			a.state.IsStreaming = false
			a.state.StreamingMessage = nil
			clear(a.state.PendingToolCalls)
			a.run = nil
			close(run.done)
			a.mu.Unlock()
		}()
		cfg := a.runConfig(ctx, skipSteering)
		a.mu.Lock()
		contextSnapshot := AgentContext{SystemPrompt: a.state.SystemPrompt, Messages: append([]AgentMessage(nil), a.state.Messages...), Tools: append([]AgentTool(nil), a.state.Tools...)}
		a.mu.Unlock()
		emit := func(e AgentEvent) error { return a.event(e) }
		var err error
		if continuation {
			_, err = RunAgentLoopContinue(ctx, contextSnapshot, &cfg, emit, ptrSignal(run.controller.Signal()), a.options.StreamFn)
		} else {
			_, err = RunAgentLoop(ctx, messages, contextSnapshot, &cfg, emit, ptrSignal(run.controller.Signal()), a.options.StreamFn)
		}
		a.mu.Lock()
		run.err = err
		a.mu.Unlock()
		if err == nil {
			return
		}
		aborted := run.controller.IsAborted()
		message := err.Error()
		stop := StopReasonError
		var diagnostics []AssistantMessageDiagnostic
		if aborted {
			stop = StopReasonAborted
			message = ABORT_ERROR_MESSAGE
		} else {
			diagnostics = []AssistantMessageDiagnostic{{Kind: "agent_lifecycle_failure", Timestamp: NowMs(), Error: map[string]any{"message": message}, Details: map[string]any{"source": "run_with_lifecycle"}}}
		}
		a.mu.Lock()
		a.state.ErrorMessage = &message
		a.mu.Unlock()
		fallback := AgentMessage{Role: "assistant", Assistant: &AssistantMessage{Content: []AssistantContent{{Type: "text", Text: &TextContent{Text: ""}}}, API: run.model.API, Provider: run.model.Provider, Model: run.model.ID, Diagnostics: diagnostics, Usage: Usage{}, StopReason: stop, ErrorMessage: &message, Timestamp: NowMs()}}
		_ = a.event(AgentEvent{Kind: "messageStart", Message: &fallback})
		_ = a.event(AgentEvent{Kind: "messageEnd", Message: &fallback})
		_ = a.event(AgentEvent{Kind: "agentEnd", Messages: []AgentMessage{fallback}, Aborted: aborted})
	}()
}
func (a *Agent) startQueued(ctx context.Context) (*agentRun, bool, error) {
	a.admission.Lock()
	a.mu.Lock()
	if a.run != nil {
		a.mu.Unlock()
		a.admission.Unlock()
		return nil, false, BusyContinueError("Agent is already processing.")
	}
	messages := a.steering.drain()
	if len(messages) == 0 {
		messages = a.followUp.drain()
	}
	if len(messages) == 0 {
		a.mu.Unlock()
		a.admission.Unlock()
		return nil, false, nil
	}
	run, err := a.claimRunLocked(ctx)
	a.mu.Unlock()
	a.admission.Unlock()
	if err != nil {
		return nil, false, err
	}
	a.launchRun(ctx, run, messages, true, false)
	return run, true, nil
}
func ptrSignal(s AbortSignal) *AbortSignal { return &s }

func NormalizePromptInput(input AgentPromptInput) []AgentMessage {
	if input.Messages != nil {
		return append([]AgentMessage(nil), input.Messages...)
	}
	if input.Text == nil {
		return nil
	}
	timestamp := NowMs()
	user := &UserMessage{Content: *input.Text, Timestamp: timestamp}
	if len(input.Images) > 0 {
		parts := []any{map[string]any{"type": "text", "text": *input.Text}}
		for _, image := range input.Images {
			parts = append(parts, map[string]any{"type": "image", "data": image.Data, "mimeType": image.MimeType})
		}
		user.Content = parts
	}
	return []AgentMessage{{Role: "user", User: user, Timestamp: timestamp}}
}

func (a *Agent) Prompt(ctx context.Context, input AgentPromptInput) error {
	a.mu.Lock()
	busy := a.run != nil
	a.mu.Unlock()
	if busy {
		return BusyContinueError("Agent is already processing a prompt. Use steer() or followUp() to queue messages, or wait for completion.")
	}
	run, err := a.start(ctx, NormalizePromptInput(input), false, nil)
	if err != nil {
		return err
	}
	return waitAgentRun(ctx, run)
}
func (a *Agent) PromptUntilAccepted(ctx context.Context, input AgentPromptInput) error {
	accepted := make(chan struct{})
	_, err := a.start(ctx, NormalizePromptInput(input), false, accepted)
	if err != nil {
		return err
	}
	<-accepted
	return nil
}
func (a *Agent) ContinueRun(ctx context.Context) error {
	a.mu.Lock()
	busy := a.run != nil
	var last *AgentMessage
	if len(a.state.Messages) > 0 {
		x := a.state.Messages[len(a.state.Messages)-1]
		last = &x
	}
	a.mu.Unlock()
	if busy {
		return BusyContinueError("Agent is already processing. Wait for completion before continuing.")
	}
	if last == nil {
		if ran, err := a.runQueued(ctx); err != nil {
			return err
		} else if ran {
			return nil
		}
		return &AgentContinueError{AgentContinueNothingToContinue, "No messages to continue from"}
	}
	if last.RoleName() == "assistant" {
		if ran, err := a.runQueued(ctx); err != nil {
			return err
		} else if ran {
			return nil
		}
		return &AgentContinueError{AgentContinueNothingToContinue, "Cannot continue from message role: assistant"}
	}
	if last.RoleName() == "custom" {
		if ran, err := a.runQueued(ctx); err != nil {
			return err
		} else if ran {
			return nil
		}
	}
	run, err := a.startMode(ctx, nil, false, nil, true)
	if err != nil {
		return err
	}
	return waitAgentRun(ctx, run)
}
func (a *Agent) runQueued(ctx context.Context) (bool, error) {
	run, started, err := a.startQueued(ctx)
	if err != nil {
		return false, err
	}
	if !started {
		return false, nil
	}
	return true, waitAgentRun(ctx, run)
}
func waitAgentRun(ctx context.Context, run *agentRun) error {
	select {
	case <-run.done:
		return run.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (a *Agent) WaitForIdleOrTimeout(ctx context.Context) error { return a.WaitForIdle(ctx) }
func (a *Agent) String() string {
	return fmt.Sprintf("Agent(model=%s, streaming=%t)", a.State().Model.ID, a.State().IsStreaming)
}
