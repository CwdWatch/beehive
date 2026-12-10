package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

const providerAdapterTestAPI = "session-engine-provider-adapter-test"
const providerAdapterTestSource = "session-engine-provider-adapter-test"

type sessionEngineAdapterTestProvider struct {
	headers         map[string]string
	transport       *types.Transport
	serviceTier     *types.ServiceTier
	payload         json.RawMessage
	responseHeaders map[string]string
	hasSignal       bool
}

func (p *sessionEngineAdapterTestProvider) API() string { return providerAdapterTestAPI }

func (p *sessionEngineAdapterTestProvider) Stream(_ ai.Model, _ ai.Context, _ *ai.StreamOptions) *ai.AssistantMessageEventStream {
	return p.completedStream()
}

func (p *sessionEngineAdapterTestProvider) StreamSimple(_ ai.Model, _ ai.Context, options *ai.SimpleStreamOptions) *ai.AssistantMessageEventStream {
	p.headers = make(map[string]string, len(options.Base.Headers))
	for name, value := range options.Base.Headers {
		p.headers[name] = value
	}
	if options.Base.Transport != nil {
		transport := *options.Base.Transport
		p.transport = &transport
	}
	if options.Base.ServiceTier != nil {
		serviceTier := *options.Base.ServiceTier
		p.serviceTier = &serviceTier
	}
	p.hasSignal = options.Base.Signal != nil
	model := &types.Model{ID: "model-id", Api: providerAdapterTestAPI}
	if options.Base.OnPayload != nil {
		payload := options.Base.OnPayload(json.RawMessage(`{"before":true}`), model)
		if payload != nil {
			p.payload = append(json.RawMessage(nil), (*payload)...)
		}
	}
	p.responseHeaders = map[string]string{"X-Result": "original"}
	if options.Base.OnResponse != nil {
		options.Base.OnResponse(types.ProviderResponse{Status: 201, Headers: p.responseHeaders}, model)
	}
	return p.completedStream()
}

func (p *sessionEngineAdapterTestProvider) completedStream() *ai.AssistantMessageEventStream {
	writer, stream := ai.NewAssistantMessageEventStream()
	writer.End(&types.AssistantMessage{StopReason: types.StopReasonStop})
	return stream
}

func TestConvertStreamEventMapsProviderPayload(t *testing.T) {
	tests := []struct {
		name     string
		typeName string
		raw      string
		kind     string
		index    int
		delta    string
		reason   agent.StopReason
	}{
		{name: "text delta", typeName: "text_delta", raw: `{"contentIndex":2,"delta":"hello","partial":{}}`, kind: "textDelta", index: 2, delta: "hello"},
		{name: "done", typeName: "done", raw: `{"reason":"toolUse","message":{}}`, kind: "done", reason: agent.StopReasonToolUse},
		{name: "done reason from message", typeName: "done", raw: `{"message":{"stopReason":"toolUse"}}`, kind: "done", reason: agent.StopReasonToolUse},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			event, err := convertStreamEvent(types.AssistantMessageEvent{Type: test.typeName, Raw: json.RawMessage(test.raw)})
			if err != nil {
				t.Fatal(err)
			}
			if event.Kind != test.kind || event.ContentIndex != test.index || event.Delta != test.delta || event.Reason != test.reason {
				t.Fatalf("event = %#v", event)
			}
		})
	}
}

func TestStreamOnceAdaptsOptionsAndHooks(t *testing.T) {
	provider := &sessionEngineAdapterTestProvider{}
	ai.RegisterAPIProvider(provider, providerAdapterTestSource)
	t.Cleanup(func() { ai.UnregisterAPIProviders(providerAdapterTestSource) })

	baseHeaders := map[string]string{"X-Shared": "base", "X-Base": "base-only"}
	requestHeaders := map[string]string{"X-Shared": "request", "X-Request": "request-only"}
	transport := agent.TransportWebsocket
	serviceTier := types.ServiceTierPriority
	var payloadModelID, responseModelID string
	var responseStatus uint16
	options := agent.StreamRequestOptions{
		Transport:   &transport,
		ServiceTier: nil,
		Headers:     requestHeaders,
		OnPayload: func(payload any, model agent.Model) (any, bool) {
			payloadModelID = model.ID
			value := payload.(map[string]any)
			value["patched"] = true
			return value, true
		},
		OnResponse: func(response agent.ProviderResponse, model agent.Model) {
			responseModelID = model.ID
			responseStatus = response.Status
			response.Headers["X-Result"] = "mutated"
		},
	}
	stream, err := streamOnce(options.Signal.Context(), types.Model{ID: "model-id", Api: providerAdapterTestAPI}, nil, &serviceTier, baseHeaders, agent.LlmContext{}, options)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err := stream.Result(); err != nil {
		t.Fatal(err)
	}

	if provider.headers["X-Shared"] != "request" || provider.headers["X-Base"] != "base-only" || provider.headers["X-Request"] != "request-only" {
		t.Fatalf("provider headers = %#v", provider.headers)
	}
	if baseHeaders["X-Shared"] != "base" || requestHeaders["X-Shared"] != "request" {
		t.Fatalf("input headers were mutated: base=%#v request=%#v", baseHeaders, requestHeaders)
	}
	if provider.transport == nil || *provider.transport != types.Transport(transport) {
		t.Fatalf("provider transport = %v", provider.transport)
	}
	if provider.serviceTier == nil || *provider.serviceTier != serviceTier || !provider.hasSignal {
		t.Fatalf("provider options lost service tier or signal: tier=%v signal=%t", provider.serviceTier, provider.hasSignal)
	}
	if payloadModelID != "model-id" {
		t.Fatalf("payload hook model id = %q", payloadModelID)
	}
	var payload map[string]any
	if err := json.Unmarshal(provider.payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["patched"] != true || payload["before"] != true {
		t.Fatalf("payload hook output = %#v", payload)
	}
	if responseModelID != "model-id" || responseStatus != 201 {
		t.Fatalf("response hook received model=%q status=%d", responseModelID, responseStatus)
	}
	if provider.responseHeaders["X-Result"] != "original" {
		t.Fatalf("response hook mutated provider headers: %#v", provider.responseHeaders)
	}
}

func TestSwitchableStreamFnWithLiveAuthHandlesResolverOutcomes(t *testing.T) {
	slot := &ProviderTargetSlot{Value: &ProviderTarget{Model: types.Model{Api: "unused"}}}
	options := agent.StreamRequestOptions{Reasoning: agent.ThinkingOff, Signal: agent.Never()}
	_, err := SwitchableStreamFnWithLiveAuth(slot, func(*types.Model) ResolvedRequestAuth {
		panic("auth resolver failed")
	})(context.Background(), agent.Model{}, agent.LlmContext{}, options)
	if err == nil || !strings.Contains(err.Error(), "auth resolver failed") {
		t.Fatalf("resolver panic error = %v", err)
	}

	controller := agent.NewAbortController()
	options.Signal = controller.Signal()
	_, err = SwitchableStreamFnWithLiveAuth(slot, func(*types.Model) ResolvedRequestAuth {
		controller.Abort()
		return ResolvedRequestAuth{OK: true}
	})(context.Background(), agent.Model{}, agent.LlmContext{}, options)
	if !agent.IsAbortError(err) {
		t.Fatalf("abort racing with auth resolution returned %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	options = agent.StreamRequestOptions{Reasoning: agent.ThinkingOff, Signal: agent.Never()}
	_, err = SwitchableStreamFnWithLiveAuth(slot, func(*types.Model) ResolvedRequestAuth {
		cancel()
		return ResolvedRequestAuth{OK: true}
	})(ctx, agent.Model{}, agent.LlmContext{}, options)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("context cancellation racing with auth resolution returned %v", err)
	}
}
