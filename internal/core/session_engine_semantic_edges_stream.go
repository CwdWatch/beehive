package core

import (
	"context"
	agent "github.com/csmoke66/beehive/internal/agent"
)

type SemanticEdgeStreamFn func(context.Context, agent.Model, agent.LlmContext, agent.StreamRequestOptions) (agent.ModelStream, error)

// WrapSemanticEdgeStream binds one request id to outbound headers and settles its ledger callback.
func WrapSemanticEdgeStream(inner SemanticEdgeStreamFn, start func() string, settle func(string, bool)) SemanticEdgeStreamFn {
	return func(ctx context.Context, m agent.Model, c agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		id := start()
		if id != "" {
			if o.Headers == nil {
				o.Headers = map[string]string{}
			}
			o.Headers[ModelRequestIDHeader] = id
			o.Headers[IdempotencyKeyHeader] = id
		}
		s, e := inner(ctx, m, c, o)
		if e != nil {
			if id != "" {
				settle(id, true)
			}
			return nil, e
		}
		if id == "" {
			return s, nil
		}
		return semanticEdgeModelStream{ModelStream: s, id: id, settle: settle}, nil
	}
}

type semanticEdgeModelStream struct {
	agent.ModelStream
	id     string
	settle func(string, bool)
	done   bool
}

func (s *semanticEdgeModelStream) Result() (agent.AssistantMessage, error) {
	m, e := s.ModelStream.Result()
	if !s.done {
		s.done = true
		s.settle(s.id, e != nil || m.StopReason == agent.StopReasonError)
	}
	return m, e
}
func (s *semanticEdgeModelStream) Close() {
	s.ModelStream.Close()
	if !s.done {
		s.done = true
		s.settle(s.id, true)
	}
}
