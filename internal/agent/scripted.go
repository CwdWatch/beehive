package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

type ScriptStep struct {
	Event   *AssistantMessageEvent
	SleepMS uint64
}
type ScriptedTurnKind uint8

const (
	ScriptedEvents ScriptedTurnKind = iota
	ScriptedFailStart
	ScriptedStalled
)

type ScriptedTurn struct {
	Kind    ScriptedTurnKind
	Steps   []ScriptStep
	Failure string
}
type ScriptToolCall struct {
	ID        string
	Name      string
	Arguments any
}
type ScriptedProvider struct {
	mu    sync.Mutex
	model Model
	turns []ScriptedTurn
	calls []LlmContext
}

func NewScriptedProvider(model Model) *ScriptedProvider { return &ScriptedProvider{model: model} }
func (p *ScriptedProvider) PushTurn(turn ScriptedTurn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.turns = append(p.turns, cloneScriptedTurn(turn))
}
func (p *ScriptedProvider) PushTextTurn(text string) {
	p.PushTurn(ScriptedTurn{Kind: ScriptedEvents, Steps: TextTurnSteps(p.model, text)})
}
func (p *ScriptedProvider) PushToolCallTurn(text *string, calls []ScriptToolCall) {
	p.PushTurn(ScriptedTurn{Kind: ScriptedEvents, Steps: ToolCallTurnSteps(p.model, text, calls)})
}
func (p *ScriptedProvider) PushStreamFailureTurn(partialText, errorMessage string) {
	p.PushTurn(ScriptedTurn{Kind: ScriptedEvents, Steps: StreamFailureSteps(p.model, partialText, errorMessage)})
}
func (p *ScriptedProvider) PushStalledTurn(partialText string) {
	base := emptyPartial(p.model)
	prelude := []ScriptStep{{Event: &AssistantMessageEvent{Kind: "start", Partial: &base}}}
	if partialText != "" {
		prelude = append(prelude, textDeltaSteps(base, 0, partialText)...)
	}
	p.PushTurn(ScriptedTurn{Kind: ScriptedStalled, Steps: prelude})
}
func (p *ScriptedProvider) Calls() []LlmContext {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]LlmContext, len(p.calls))
	for i, call := range p.calls {
		out[i] = cloneLlmContext(call)
	}
	return out
}
func (p *ScriptedProvider) Stream(_ context.Context, _ Model, request LlmContext, options StreamRequestOptions) (ModelStream, error) {
	p.mu.Lock()
	p.calls = append(p.calls, cloneLlmContext(request))
	if len(p.turns) == 0 {
		p.mu.Unlock()
		return nil, errors.New("ScriptedProvider exhausted: no scripted turn available")
	}
	turn := p.turns[0]
	p.turns = p.turns[1:]
	p.mu.Unlock()
	if turn.Kind == ScriptedFailStart {
		return nil, errors.New(turn.Failure)
	}
	stream := NewEventStream()
	go func() {
		for _, step := range turn.Steps {
			if step.Event == nil {
				timer := time.NewTimer(time.Duration(step.SleepMS) * time.Millisecond)
				select {
				case <-stream.done:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					return
				case <-options.Signal.Aborted():
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					stream.End(nil, AbortedError{})
					return
				case <-timer.C:
				}
				continue
			}
			if !stream.Push(*step.Event) {
				return
			}
			if step.Event.TerminalMessage() != nil {
				stream.End(nil, nil)
				return
			}
		}
		if turn.Kind == ScriptedStalled {
			select {
			case <-stream.done:
				return
			case <-options.Signal.Aborted():
				stream.End(nil, AbortedError{})
				return
			}
		}
		stream.End(nil, nil)
	}()
	return stream, nil
}
func cloneScriptedTurn(turn ScriptedTurn) ScriptedTurn {
	out := ScriptedTurn{Kind: turn.Kind, Failure: turn.Failure, Steps: make([]ScriptStep, len(turn.Steps))}
	for i, step := range turn.Steps {
		out.Steps[i].SleepMS = step.SleepMS
		if step.Event != nil {
			event := cloneAssistantMessageEvent(*step.Event)
			out.Steps[i].Event = &event
		}
	}
	return out
}
func cloneLlmContext(ctx LlmContext) LlmContext {
	out := ctx
	out.Messages = append([]AgentMessage(nil), ctx.Messages...)
	for i, message := range ctx.Messages {
		out.Messages[i] = cloneAgentMessage(message)
	}
	out.Tools = append([]ToolDefinition(nil), ctx.Tools...)
	if ctx.SystemPrompt != nil {
		v := *ctx.SystemPrompt
		out.SystemPrompt = &v
	}
	if ctx.TailContext != nil {
		v := *ctx.TailContext
		out.TailContext = &v
	}
	return out
}
func cloneAgentMessage(message AgentMessage) AgentMessage {
	out := message
	out.Content = append(json.RawMessage(nil), message.Content...)
	if message.Assistant != nil {
		v := cloneAssistantMessage(*message.Assistant)
		out.Assistant = &v
	}
	if message.User != nil {
		v := *message.User
		v.Content = cloneScriptValue(v.Content)
		out.User = &v
	}
	if message.ToolResult != nil {
		v := *message.ToolResult
		v.Content = append([]ToolResultContent(nil), v.Content...)
		for i, item := range v.Content {
			if item.Text != nil {
				x := *item.Text
				v.Content[i].Text = &x
			}
			if item.Image != nil {
				x := *item.Image
				v.Content[i].Image = &x
			}
		}
		v.Details = cloneScriptValue(v.Details)
		out.ToolResult = &v
	}
	if message.Payload != nil {
		out.Payload = cloneScriptValue(message.Payload).(map[string]any)
	}
	return out
}
func cloneScriptValue(value any) any {
	encoded, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var copyValue any
	if json.Unmarshal(encoded, &copyValue) != nil {
		return value
	}
	return copyValue
}

func emptyPartial(model Model) AssistantMessage {
	return AssistantMessage{Content: []AssistantContent{}, API: model.API, Provider: model.Provider, Model: model.ID, Usage: ZeroUsage(), StopReason: StopReasonStop, Timestamp: NowMs()}
}
func textDeltaSteps(base AssistantMessage, index int, text string) []ScriptStep {
	partial := cloneAssistantMessage(base)
	partial.Content = append(partial.Content, AssistantContent{Type: "text", Text: &TextContent{Text: ""}})
	steps := []ScriptStep{{Event: &AssistantMessageEvent{Kind: "textStart", ContentIndex: index, Partial: cloneAssistantPtr(partial)}}}
	textIndex := len(partial.Content) - 1
	bytes := []byte(text)
	for len(bytes) > 0 {
		size := 8
		if len(bytes) < size {
			size = len(bytes)
		}
		delta := strings.ToValidUTF8(string(bytes[:size]), "�")
		bytes = bytes[size:]
		partial.Content[textIndex].Text.Text += delta
		steps = append(steps, ScriptStep{Event: &AssistantMessageEvent{Kind: "textDelta", ContentIndex: index, Delta: delta, Partial: cloneAssistantPtr(partial)}})
	}
	content := partial.Content[textIndex].Text.Text
	steps = append(steps, ScriptStep{Event: &AssistantMessageEvent{Kind: "textEnd", ContentIndex: index, Content: content, Partial: cloneAssistantPtr(partial)}})
	return steps
}
func TextTurnSteps(model Model, text string) []ScriptStep {
	base := emptyPartial(model)
	steps := []ScriptStep{{Event: &AssistantMessageEvent{Kind: "start", Partial: cloneAssistantPtr(base)}}}
	steps = append(steps, textDeltaSteps(base, 0, text)...)
	var final AssistantMessage
	for i := len(steps) - 1; i >= 0; i-- {
		if e := steps[i].Event; e != nil && e.Kind == "textEnd" && e.Partial != nil {
			final = cloneAssistantMessage(*e.Partial)
			break
		}
	}
	if final.API == "" && final.Model == "" {
		final = cloneAssistantMessage(base)
		final.Content = append(final.Content, AssistantContent{Type: "text", Text: &TextContent{Text: text}})
	}
	steps = append(steps, ScriptStep{Event: &AssistantMessageEvent{Kind: "done", Reason: StopReasonStop, Message: &final}})
	return steps
}
func ToolCallTurnSteps(model Model, text *string, calls []ScriptToolCall) []ScriptStep {
	base := emptyPartial(model)
	steps := []ScriptStep{{Event: &AssistantMessageEvent{Kind: "start", Partial: cloneAssistantPtr(base)}}}
	partial := cloneAssistantMessage(base)
	index := 0
	if text != nil {
		steps = append(steps, textDeltaSteps(partial, 0, *text)...)
		partial.Content = append(partial.Content, AssistantContent{Type: "text", Text: &TextContent{Text: *text}})
		index = 1
	}
	for _, call := range calls {
		arguments, err := json.Marshal(call.Arguments)
		if err != nil {
			arguments = []byte("{}")
		}
		toolCall := ToolCall{ID: call.ID, Name: call.Name, Arguments: arguments}
		steps = append(steps, ScriptStep{Event: &AssistantMessageEvent{Kind: "toolCallStart", ContentIndex: index, Partial: cloneAssistantPtr(partial)}}, ScriptStep{Event: &AssistantMessageEvent{Kind: "toolCallDelta", ContentIndex: index, Delta: string(arguments), Partial: cloneAssistantPtr(partial)}})
		partial.Content = append(partial.Content, AssistantContent{Type: "toolCall", ToolCall: &toolCall})
		steps = append(steps, ScriptStep{Event: &AssistantMessageEvent{Kind: "toolCallEnd", ContentIndex: index, ToolCall: cloneToolCallPtr(toolCall), Partial: cloneAssistantPtr(partial)}})
		index++
	}
	steps = append(steps, ScriptStep{Event: &AssistantMessageEvent{Kind: "done", Reason: StopReasonToolUse, Message: &partial}})
	return steps
}
func StreamFailureSteps(model Model, partialText, errorMessage string) []ScriptStep {
	base := emptyPartial(model)
	steps := []ScriptStep{{Event: &AssistantMessageEvent{Kind: "start", Partial: cloneAssistantPtr(base)}}}
	steps = append(steps, textDeltaSteps(base, 0, partialText)...)
	failed := cloneAssistantMessage(base)
	failed.Content = append(failed.Content, AssistantContent{Type: "text", Text: &TextContent{Text: partialText}})
	failed.StopReason = StopReasonError
	failed.ErrorMessage = &errorMessage
	steps = append(steps, ScriptStep{Event: &AssistantMessageEvent{Kind: "error", Reason: StopReasonError, Error: &failed}})
	return steps
}
func cloneAssistantPtr(message AssistantMessage) *AssistantMessage {
	copy := cloneAssistantMessage(message)
	return &copy
}
func cloneToolCallPtr(call ToolCall) *ToolCall {
	copy := call
	copy.Arguments = append(json.RawMessage(nil), call.Arguments...)
	return &copy
}
