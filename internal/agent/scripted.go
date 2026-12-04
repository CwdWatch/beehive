package agent

import (
	"context"
	"errors"
	"sync"
)

type ScriptedTurn struct {
	Events  []AssistantMessageEvent
	Message *AssistantMessage
	Err     error
}
type ScriptedProvider struct {
	mu    sync.Mutex
	model Model
	turns []ScriptedTurn
	calls []LlmContext
}

func NewScriptedProvider(model Model) *ScriptedProvider { return &ScriptedProvider{model: model} }
func (p *ScriptedProvider) PushTurn(t ScriptedTurn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.turns = append(p.turns, t)
}
func (p *ScriptedProvider) Calls() []LlmContext {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]LlmContext(nil), p.calls...)
}
func (p *ScriptedProvider) Stream(ctx context.Context, model Model, request LlmContext, options StreamRequestOptions) (ModelStream, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, request)
	if len(p.turns) == 0 {
		return nil, errors.New("no scripted turn available")
	}
	turn := p.turns[0]
	p.turns = p.turns[1:]
	stream := NewEventStream()
	go func() {
		for _, e := range turn.Events {
			select {
			case <-ctx.Done():
				stream.End(nil, ctx.Err())
				return
			case <-options.Signal.Aborted():
				stream.End(nil, AbortedError{})
				return
			default:
				stream.Push(e)
			}
		}
		stream.End(turn.Message, turn.Err)
	}()
	return stream, nil
}
