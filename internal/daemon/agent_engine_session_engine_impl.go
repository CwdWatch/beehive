package daemon

import (
	"context"
	"errors"
	"sync"
)

// AgentEngineSessionImpl binds turn and compaction operations for one live session.
type AgentEngineSessionImpl struct {
	mu                         sync.RWMutex
	runPrompt                  func(context.Context, PromptRequest, func(EngineEvent) bool) error
	runCompaction              func(context.Context, CompactionRequest) (CompactionOutcome, error)
	runSideQuestion            func(context.Context, SideQuestionRequest, func(string) bool) (string, error)
	abort                      context.CancelFunc
	steeringMode, followUpMode string
}

// Bind installs the concrete core-session operations atomically.
func (e *AgentEngineSessionImpl) Bind(prompt func(context.Context, PromptRequest, func(EngineEvent) bool) error, compact func(context.Context, CompactionRequest) (CompactionOutcome, error), side func(context.Context, SideQuestionRequest, func(string) bool) (string, error), abort context.CancelFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.runPrompt = prompt
	e.runCompaction = compact
	e.runSideQuestion = side
	e.abort = abort
}

// RunPrompt dispatches to the live turn runner.
func (e *AgentEngineSessionImpl) RunPrompt(ctx context.Context, request PromptRequest, emit func(EngineEvent) bool) error {
	e.mu.RLock()
	run := e.runPrompt
	e.mu.RUnlock()
	if run == nil {
		return errors.New("session turn runner is not bound")
	}
	return run(ctx, request, emit)
}

// RunCompaction dispatches the session-owned compaction operation.
func (e *AgentEngineSessionImpl) RunCompaction(ctx context.Context, request CompactionRequest) (CompactionOutcome, error) {
	e.mu.RLock()
	run := e.runCompaction
	e.mu.RUnlock()
	if run == nil {
		return CompactionOutcome{}, errors.New("session compaction runner is not bound")
	}
	return run(ctx, request)
}

// RunSideQuestion runs a detached question turn.
func (e *AgentEngineSessionImpl) RunSideQuestion(ctx context.Context, request SideQuestionRequest, emit func(string) bool) (string, error) {
	e.mu.RLock()
	run := e.runSideQuestion
	e.mu.RUnlock()
	if run == nil {
		return "", errors.New("session side-question runner is not bound")
	}
	return run(ctx, request, emit)
}

// AbortInFlightTurn cancels the current provider operation if one is bound.
func (e *AgentEngineSessionImpl) AbortInFlightTurn() {
	e.mu.RLock()
	abort := e.abort
	e.mu.RUnlock()
	if abort != nil {
		abort()
	}
}

// SetQueueModes applies steering/follow-up delivery modes live.
func (e *AgentEngineSessionImpl) SetQueueModes(steering, followUp string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.steeringMode = steering
	e.followUpMode = followUp
}

var _ SessionEngine = (*AgentEngineSessionImpl)(nil)
