package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"sync"

	agent "github.com/csmoke66/beehive/internal/agent"
)

type SemanticEdgeStreamFn func(context.Context, agent.Model, agent.LlmContext, agent.StreamRequestOptions) (agent.ModelStream, error)

// WrapSemanticStreamFn binds a semantic request id to a provider turn and records its terminal outcome.
func WrapSemanticStreamFn(recorder *SemanticEdgeRecorder, inner agent.StreamFn) agent.StreamFn {
	return func(ctx context.Context, model agent.Model, llmContext agent.LlmContext, options agent.StreamRequestOptions) (agent.ModelStream, error) {
		if recorder == nil {
			return inner(ctx, model, llmContext, options)
		}
		requestID := recorder.StartTurnRequest(semanticTurnFingerprint(model, llmContext, options))
		if requestID == nil {
			return inner(ctx, model, llmContext, options)
		}
		options.Headers = semanticEdgeModelRequestHeadersWith(options.Headers, *requestID)
		pending := &pendingSemanticRequest{recorder: recorder, requestID: *requestID, armed: true}
		defer pending.failIfArmed()
		stream, err := inner(ctx, model, llmContext, options)
		if err != nil {
			return nil, err
		}
		if stream == nil {
			return nil, nil
		}
		pending.armed = false
		return &semanticEdgeModelStream{ModelStream: stream, id: *requestID, recorder: recorder}, nil
	}
}

func semanticEdgeModelRequestHeadersWith(existing map[string]string, requestID string) map[string]string {
	headers := make(map[string]string, len(existing)+2)
	for key, value := range existing {
		headers[key] = value
	}
	for key, value := range SemanticEdgeModelRequestHeaders(requestID) {
		headers[key] = value
	}
	return headers
}

type pendingSemanticRequest struct {
	recorder  *SemanticEdgeRecorder
	requestID string
	armed     bool
}

func (pending *pendingSemanticRequest) failIfArmed() {
	if pending.armed {
		pending.recorder.FailRequest(pending.requestID)
	}
}

// WrapSemanticEdgeStream retains the callback adapter used by callers without a recorder.
func WrapSemanticEdgeStream(inner SemanticEdgeStreamFn, start func() string, settle func(string, bool)) SemanticEdgeStreamFn {
	return func(ctx context.Context, model agent.Model, llmContext agent.LlmContext, options agent.StreamRequestOptions) (agent.ModelStream, error) {
		id := start()
		if id == "" {
			return inner(ctx, model, llmContext, options)
		}
		options.Headers = semanticEdgeModelRequestHeadersWith(options.Headers, id)
		stream, err := inner(ctx, model, llmContext, options)
		if err != nil {
			settle(id, true)
			return nil, err
		}
		if stream == nil {
			settle(id, true)
			return nil, nil
		}
		return &semanticEdgeModelStream{ModelStream: stream, id: id, settle: settle}, nil
	}
}

type semanticEdgeModelStream struct {
	agent.ModelStream
	id       string
	recorder *SemanticEdgeRecorder
	settle   func(string, bool)
	mu       sync.Mutex
	done     bool
}

func (stream *semanticEdgeModelStream) settleRequest(failed bool) {
	stream.mu.Lock()
	if stream.done {
		stream.mu.Unlock()
		return
	}
	stream.done = true
	stream.mu.Unlock()
	if stream.recorder != nil {
		if failed {
			stream.recorder.FailRequest(stream.id)
		} else {
			stream.recorder.FinishRequest(stream.id)
		}
	} else if stream.settle != nil {
		stream.settle(stream.id, failed)
	}
}

func failedSemanticMessage(message agent.AssistantMessage) bool {
	return message.StopReason == agent.StopReasonError || message.StopReason == agent.StopReasonAborted
}

func (stream *semanticEdgeModelStream) NextEvent(ctx context.Context) (*agent.AssistantMessageEvent, error) {
	event, err := stream.ModelStream.NextEvent(ctx)
	if err != nil {
		stream.settleRequest(true)
		return event, err
	}
	if event != nil {
		if terminal := event.TerminalMessage(); terminal != nil {
			stream.settleRequest(failedSemanticMessage(*terminal))
		}
	}
	return event, nil
}

func (stream *semanticEdgeModelStream) Result() (agent.AssistantMessage, error) {
	message, err := stream.ModelStream.Result()
	stream.settleRequest(err != nil || failedSemanticMessage(message))
	return message, err
}

func (stream *semanticEdgeModelStream) Close() {
	stream.settleRequest(true)
	stream.ModelStream.Close()
}

func semanticTurnFingerprint(model agent.Model, llmContext agent.LlmContext, options agent.StreamRequestOptions) [32]byte {
	var systemPromptDigest *[32]byte
	if llmContext.SystemPrompt != nil {
		digest := sha256.Sum256([]byte(*llmContext.SystemPrompt))
		systemPromptDigest = &digest
	}
	var lastMessageDigest *[32]byte
	if count := len(llmContext.Messages); count != 0 {
		digest := semanticJSONDigest(llmContext.Messages[count-1])
		lastMessageDigest = &digest
	}
	body := map[string]any{
		"provider":           model.Provider,
		"model":              model.ID,
		"reasoning":          options.Reasoning,
		"temperature":        options.Temperature,
		"maxTokens":          options.MaxTokens,
		"serviceTier":        options.ServiceTier,
		"systemPromptDigest": systemPromptDigest,
		"messageCount":       len(llmContext.Messages),
		"lastMessageDigest":  lastMessageDigest,
		"toolsDigest":        semanticJSONDigest(llmContext.Tools),
	}
	return semanticJSONDigest(body)
}

func semanticJSONDigest(value any) [32]byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		return sha256.Sum256(nil)
	}
	return sha256.Sum256(encoded)
}
