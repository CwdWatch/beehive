package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

// JSONRoundTrip crosses crate-style wire boundaries without sharing concrete types.
func JSONRoundTrip[T any, U any](value T) (U, bool) {
	var out U
	b, e := json.Marshal(value)
	if e != nil {
		return out, false
	}
	e = json.Unmarshal(b, &out)
	return out, e == nil
}
func MapThinkingLevel(v types.ModelThinkingLevel) agent.ThinkingLevel { return agent.ThinkingLevel(v) }
func ModelThinkingLevel(v agent.ThinkingLevel) types.ModelThinkingLevel {
	return types.ModelThinkingLevel(v)
}

type ProviderTarget struct {
	APIKey      *string
	Model       types.Model
	ServiceTier *types.ServiceTier
	Headers     map[string]string
}
type LiveAuthResolver func(*types.Model) ResolvedRequestAuth
type ResolvedRequestAuth struct {
	OK           bool
	APIKey       *string
	Headers      map[string]string
	Error        *string
	RequestModel *types.Model
}

func currentProviderTarget(slot *struct {
	sync.RWMutex
	value *ProviderTarget
}) (ProviderTarget, error) {
	slot.RLock()
	defer slot.RUnlock()
	if slot.value == nil {
		return ProviderTarget{}, errors.New("provider target not set before the first stream")
	}
	return *slot.value, nil
}

// ProviderTargetSlot is a live target that can be swapped between provider calls.
type ProviderTargetSlot struct {
	sync.RWMutex
	Value *ProviderTarget
}

func (s *ProviderTargetSlot) get() (ProviderTarget, error) {
	s.RLock()
	defer s.RUnlock()
	if s.Value == nil {
		return ProviderTarget{}, errors.New("provider target not set before the first stream")
	}
	return *s.Value, nil
}
func SwitchableStreamFn(slot *ProviderTargetSlot) agent.StreamFn {
	return switchableStreamFn(slot, nil)
}
func SwitchableStreamFnWithLiveAuth(slot *ProviderTargetSlot, resolver LiveAuthResolver) agent.StreamFn {
	return switchableStreamFn(slot, resolver)
}
func switchableStreamFn(slot *ProviderTargetSlot, resolver LiveAuthResolver) agent.StreamFn {
	return func(ctx context.Context, _ agent.Model, c agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		t, e := slot.get()
		if e != nil {
			return nil, e
		}
		if resolver != nil {
			ch := make(chan ResolvedRequestAuth, 1)
			go func() { ch <- resolver(&t.Model) }()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-o.Signal.Done():
				return nil, errors.New("Request was aborted")
			case r := <-ch:
				if !r.OK {
					if r.Error != nil {
						return nil, errors.New(*r.Error)
					}
					return nil, errors.New("request auth resolution failed")
				}
				t.APIKey = r.APIKey
				t.Headers = r.Headers
				if r.RequestModel != nil {
					t.Model = *r.RequestModel
				}
			}
		}
		return StreamOnce(t.Model, t.APIKey, t.ServiceTier, t.Headers, c, o)
	}
}
func StreamOnce(model types.Model, key *string, tier *types.ServiceTier, headers map[string]string, c agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
	msgs := make([]types.Message, 0, len(c.Messages))
	for _, v := range c.Messages {
		if x, ok := JSONRoundTrip[agent.AgentMessage, types.Message](v); ok {
			msgs = append(msgs, x)
		}
	}
	tools := make([]types.Tool, 0, len(c.Tools))
	for _, v := range c.Tools {
		if x, ok := JSONRoundTrip[agent.ToolDefinition, types.Tool](v); ok {
			tools = append(tools, x)
		}
	}
	sys := c.SystemPrompt
	tail := c.TailContext
	if model.Api != "openai-codex-responses" && model.Api != "openai-responses" && tail != nil {
		if sys == nil {
			sys = tail
		} else {
			x := *sys + "\n\n" + *tail
			sys = &x
		}
		tail = nil
	}
	ac := types.Context{SystemPrompt: sys, Messages: msgs, Tools: tools}
	cancel, cancelFn := context.WithCancel(ctxOrBackground(o))
	base := ai.StreamOptions{Temperature: o.Temperature, MaxTokens: o.MaxTokens, Signal: cancel, APIKey: key, Transport: o.Transport, ServiceTier: tier, SessionID: o.SessionID, TailContext: tail, Headers: headers}
	if base.Headers == nil {
		base.Headers = map[string]string{}
	}
	for k, v := range o.Headers {
		base.Headers[k] = v
	}
	reason := types.ModelThinkingLevel(o.Reasoning)
	stream := ai.GetAPIProvider(model.Api).StreamSimple(model, ac, &ai.SimpleStreamOptions{Base: base, Reasoning: &reason})
	events := agent.NewEventStream()
	go func() {
		defer cancelFn()
		for {
			ev, ok := stream.NextEventContext(cancel)
			if !ok {
				break
			}
			raw, _ := json.Marshal(ev)
			var a agent.AssistantMessageEvent
			_ = json.Unmarshal(raw, &a)
			events.Push(a)
		}
		result := stream.ResultContext(context.Background())
		if result == nil {
			events.End(nil, fmt.Errorf("provider stream ended without result"))
			return
		}
		out, ok := JSONRoundTrip[types.AssistantMessage, agent.AssistantMessage](*result)
		if !ok {
			events.End(nil, fmt.Errorf("assistant wire shape mismatch"))
			return
		}
		events.End(&out, nil)
	}()
	return &adapterModelStream{events: events, cancel: cancelFn}, nil
}
func ctxOrBackground(o agent.StreamRequestOptions) context.Context { return context.Background() }

type adapterModelStream struct {
	events *agent.EventStream
	cancel context.CancelFunc
	once   sync.Once
}

func (s *adapterModelStream) NextEvent(ctx context.Context) (*agent.AssistantMessageEvent, error) {
	return s.events.NextEvent(ctx)
}
func (s *adapterModelStream) Result() (agent.AssistantMessage, error) { return s.events.Result() }
func (s *adapterModelStream) Close()                                  { s.once.Do(s.cancel); s.events.Close() }
func RealStreamFn(key *string, model types.Model) agent.StreamFn {
	slot := &ProviderTargetSlot{Value: &ProviderTarget{APIKey: key, Model: model}}
	return SwitchableStreamFn(slot)
}

var _ atomic.Bool
