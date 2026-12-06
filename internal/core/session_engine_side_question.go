package core

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	agent "github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

const sideQuestionInstruction = "The user asked this via `/btw` — a temporary side thread cloned from the main conversation to answer a question without interrupting the main work. Tools (including `python_repl`) are deactivated in this side thread and return an error if called; answer using only the conversation context above. The user may send follow-up side questions. Nothing here is added to the main session, so don’t start or plan main-session work from this thread."
const sideQuestionToolBlocked = "Tools are deactivated in this side thread. Answer from the conversation context."
const sideQuestionMaxTurns = 3

func SideQuestionPrompt(question string, isFirstTurn bool) string {
	body := question
	if isFirstTurn {
		body = sideQuestionInstruction + "\n\n" + question
	}
	return "<side_question>\n" + body + "\n</side_question>"
}

type SideQuestionTurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}
type SideQuestionStatus string

const (
	SideQuestionComplete  SideQuestionStatus = "complete"
	SideQuestionCancelled SideQuestionStatus = "cancelled"
	SideQuestionError     SideQuestionStatus = "error"
)

type SideQuestionResult struct {
	Status       SideQuestionStatus `json:"status"`
	Answer       string             `json:"answer"`
	ErrorMessage *string            `json:"errorMessage,omitempty"`
	Usage        any                `json:"usage,omitempty"`
}

func assistantText(m *agent.AssistantMessage) string {
	if m == nil {
		return ""
	}
	var b strings.Builder
	for _, c := range m.Content {
		if c.Type == "text" && c.Text != nil {
			b.WriteString(c.Text.Text)
		}
	}
	return b.String()
}
func assistantTurnsAfter(a *agent.Agent, n int) []agent.AssistantMessage {
	s := a.State()
	if n > len(s.Messages) {
		return nil
	}
	var out []agent.AssistantMessage
	for _, m := range s.Messages[n:] {
		if m.Assistant != nil {
			out = append(out, *m.Assistant)
		}
	}
	return out
}
func sideFailure(answer, msg string) SideQuestionResult {
	return SideQuestionResult{Status: SideQuestionError, Answer: answer, ErrorMessage: &msg}
}
func RunSideQuestion(ctx context.Context, parent *agent.Agent, stream agent.StreamFn, question string, previous []SideQuestionTurn, policy ProviderRetryPolicy, signal agent.AbortSignal, sink func(string) bool) (result SideQuestionResult) {
	state := parent.State()
	if state.Model.ID == "unknown" {
		return sideFailure("", "Select a model before asking a side question")
	}
	messages := ProjectLoopHistoryToolOutputReleases(append([]agent.AgentMessage(nil), state.Messages...))
	for i, t := range previous {
		messages = append(messages, agent.User(SideQuestionPrompt(t.Question, i == 0)), agent.AgentMessage{Role: "assistant", Assistant: &agent.AssistantMessage{Content: []agent.AssistantContent{{Type: "text", Text: &agent.TextContent{Text: t.Answer}}}, API: state.Model.API, Provider: state.Model.Provider, Model: state.Model.ID, StopReason: agent.StopReasonStop}})
	}
	count := len(messages)
	turns := uint32(0)
	stop := func(_ context.Context, c agent.ShouldStopAfterTurnContext) (bool, error) {
		turns++
		hasToolCall := len(c.Message.ToolCalls()) > 0
		return turns >= sideQuestionMaxTurns || !hasToolCall, nil
	}
	block := func(_ context.Context, _ agent.BeforeToolCallContext, _ agent.AbortSignal) (*agent.BeforeToolCallResult, error) {
		reason := sideQuestionToolBlocked
		return &agent.BeforeToolCallResult{Block: true, Reason: &reason}, nil
	}
	transport := agent.TransportSSE
	clone := parent.CloneWithOptions(agent.AgentOptions{
		InitialState:         agent.AgentInitialState{Messages: messages},
		StreamFn:             stream,
		ShouldStopAfterTurn:  stop,
		ShouldStopBeforeTurn: func() bool { return false },
		GetContinuationMessages: func(context.Context, agent.ShouldStopAfterTurnContext, agent.AbortSignal) ([]agent.AgentMessage, error) {
			return nil, nil
		},
		BeforeToolCall: block,
		AfterToolCall: func(context.Context, agent.AfterToolCallContext, agent.AbortSignal) (*agent.AfterToolCallResult, error) {
			return nil, nil
		},
		ToolResultLanding:     func(*agent.ToolResultMessage, []agent.AgentMessage, []agent.ToolResultMessage, agent.Model) {},
		MessageHistoryChanged: func([]agent.AgentMessage) {},
		Transport:             &transport,
	})
	var billed agent.Usage
	partial := ""
	var sinkCancelled atomic.Bool
	sub := clone.Subscribe(func(e agent.AgentEvent, _ agent.AbortSignal) error {
		if e.Message == nil || e.Message.Assistant == nil {
			return nil
		}
		m := e.Message.Assistant
		if e.Kind == "messageEnd" {
			billed.Input += m.Usage.Input
			billed.Output += m.Usage.Output
			billed.CacheRead += m.Usage.CacheRead
			billed.CacheWrite += m.Usage.CacheWrite
			billed.TotalTokens += m.Usage.TotalTokens
			billed.Cost.Input += m.Usage.Cost.Input
			billed.Cost.Output += m.Usage.Cost.Output
			billed.Cost.CacheRead += m.Usage.Cost.CacheRead
			billed.Cost.CacheWrite += m.Usage.Cost.CacheWrite
			billed.Cost.Total += m.Usage.Cost.Total
		}
		if e.Kind != "messageUpdate" && e.Kind != "messageEnd" {
			return nil
		}
		text := assistantText(m)
		if text != "" && text != partial {
			partial = text
			if sink != nil && !sink(text) {
				sinkCancelled.Store(true)
				clone.Abort()
			}
		}
		return nil
	})
	defer sub.Unsubscribe()
	watchDone := make(chan struct{})
	go func() {
		select {
		case <-signal.Aborted():
			clone.Abort()
		case <-watchDone:
		}
	}()
	defer close(watchDone)
	defer func() {
		result.Usage = NewModelUsage("side_question", state.Model.Provider, state.Model.ID, ModelTokenUsage{InputTokens: billed.Input, OutputTokens: billed.Output, CacheRead: billed.CacheRead, CacheWrite: billed.CacheWrite, TotalTokens: billed.TotalTokens, Cost: types.UsageCost{Input: types.JsNumber(billed.Cost.Input), Output: types.JsNumber(billed.Cost.Output), CacheRead: types.JsNumber(billed.Cost.CacheRead), CacheWrite: types.JsNumber(billed.Cost.CacheWrite), Total: types.JsNumber(billed.Cost.Total)}})
	}()
	answer := ""
	retries := uint32(0)
	max := uint32(0)
	if policy.Enabled {
		max = policy.MaxRetries
	}
	for attempt := uint32(0); ; attempt++ {
		if signal.IsAborted() {
			clone.Abort()
			return SideQuestionResult{Status: SideQuestionCancelled, Answer: answer}
		}
		prompt := SideQuestionPrompt(question, len(previous) == 0)
		var err error
		if attempt == 0 {
			err = clone.Prompt(ctx, agent.PromptText(prompt))
		} else {
			s := clone.State()
			if len(s.Messages) > 0 {
				clone.SetMessages(s.Messages[:len(s.Messages)-1])
			}
			err = clone.ContinueRun(ctx)
		}
		if partial != "" {
			answer = partial
		}
		if sinkCancelled.Load() {
			return SideQuestionResult{Status: SideQuestionCancelled, Answer: answer}
		}
		if signal.IsAborted() || errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return SideQuestionResult{Status: SideQuestionCancelled, Answer: answer}
		}
		turnsAfter := assistantTurnsAfter(clone, count)
		if len(turnsAfter) == 0 {
			if signal.IsAborted() {
				return SideQuestionResult{Status: SideQuestionCancelled, Answer: answer}
			}
			msg := "Side question produced no assistant message"
			if e := clone.State().ErrorMessage; e != nil {
				msg = *e
			} else if err != nil {
				msg = err.Error()
			}
			return sideFailure(answer, msg)
		}
		last := turnsAfter[len(turnsAfter)-1]
		if last.StopReason != agent.StopReasonError {
			ans := assistantText(&last)
			if len(last.ToolCalls()) > 0 {
				for i := len(turnsAfter) - 1; i >= 0; i-- {
					if x := assistantText(&turnsAfter[i]); x != "" {
						ans = x
						break
					}
				}
			}
			return SideQuestionResult{Status: SideQuestionComplete, Answer: ans}
		}
		if retries >= max || IsAgentLifecycleFailure(&last) || IsPermanentProviderFailureKind(ProviderStreamFailureKind(&last), retries, ProviderStreamFailureStatus(&last)) {
			msg := "Side question produced no assistant message"
			if last.ErrorMessage != nil {
				msg = *last.ErrorMessage
			}
			return sideFailure(answer, msg)
		}
		delay := ProviderRetryDelayFor(retries+1, ProviderStreamFailureRetryAfterMS(&last), HasProviderStreamFailure(&last), policy)
		if delay.ExceedsCap {
			return sideFailure(answer, "provider retry delay exceeds cap")
		}
		timer := time.NewTimer(time.Duration(delay.DelayMS) * time.Millisecond)
		select {
		case <-signal.Aborted():
			timer.Stop()
			clone.Abort()
			return SideQuestionResult{Status: SideQuestionCancelled, Answer: answer}
		case <-ctx.Done():
			timer.Stop()
			clone.Abort()
			return SideQuestionResult{Status: SideQuestionCancelled, Answer: answer}
		case <-timer.C:
		}
		retries++
	}
}
