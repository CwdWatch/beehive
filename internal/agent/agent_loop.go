package agent

import "context"

type AgentEventSink func(AgentEvent) error
type ProviderMessages struct {
	Messages    []AgentMessage
	TailContext *string
}
type ConvertToLlmFn func(context.Context, []AgentMessage) (ProviderMessages, error)
type TransformContextFn func(context.Context, []AgentMessage, AbortSignal) ([]AgentMessage, error)
type GetSystemPromptFn func() string
type GetApiKeyFn func(context.Context, string) (*string, error)
type ShouldStopAfterTurnFn func(context.Context, ShouldStopAfterTurnContext) (bool, error)
type ShouldStopBeforeTurnFn func() bool
type PollMessagesFn func(context.Context) ([]AgentMessage, error)
type GetContinuationMessagesFn func(context.Context, ShouldStopAfterTurnContext, AbortSignal) ([]AgentMessage, error)
type BeforeToolCallFn func(context.Context, BeforeToolCallContext, AbortSignal) (*BeforeToolCallResult, error)
type AfterToolCallFn func(context.Context, AfterToolCallContext, AbortSignal) (*AfterToolCallResult, error)
type ToolResultLandingFn func(*ToolResultMessage, []AgentMessage, []ToolResultMessage, Model)
type AgentLoopConfig struct {
	Model                   Model
	APIKey                  *string
	Temperature             *float64
	MaxTokens               *uint64
	Reasoning               ThinkingLevel
	SessionID               *string
	Transport               *Transport
	ServiceTier             *ServiceTier
	ConvertToLlm            ConvertToLlmFn
	TransformContext        TransformContextFn
	GetSystemPrompt         GetSystemPromptFn
	GetApiKey               GetApiKeyFn
	ShouldStopAfterTurn     ShouldStopAfterTurnFn
	ShouldStopBeforeTurn    ShouldStopBeforeTurnFn
	GetSteeringMessages     PollMessagesFn
	GetFollowUpMessages     PollMessagesFn
	GetContinuationMessages GetContinuationMessagesFn
	ToolExecution           ToolExecutionMode
	ToolProgress            ToolProgressCadence
	BeforeToolCall          BeforeToolCallFn
	AfterToolCall           AfterToolCallFn
	ToolResultLanding       ToolResultLandingFn
}

func NewAgentLoopConfig(model Model, convert ConvertToLlmFn) AgentLoopConfig {
	return AgentLoopConfig{Model: model, ConvertToLlm: convert, Reasoning: ThinkingOff, ToolExecution: ToolExecutionParallel, ToolProgress: DefaultToolProgressCadence()}
}
func DefaultConvertToLlm() ConvertToLlmFn {
	return func(_ context.Context, messages []AgentMessage) (ProviderMessages, error) {
		standard := make([]AgentMessage, 0, len(messages))
		for _, message := range messages {
			switch message.RoleName() {
			case "user", "assistant", "toolResult":
				standard = append(standard, message)
			}
		}
		return ProviderMessages{Messages: standard}, nil
	}
}

type BeforeToolCallResult struct {
	Block  bool
	Reason *string
}
type AfterToolCallResult struct {
	Content   []ToolResultContent
	Details   any
	IsError   *bool
	Terminate *bool
}
type BeforeToolCallContext struct {
	AssistantMessage AssistantMessage
	ToolCall         ToolCall
	Args             any
	Context          AgentContext
}
type AfterToolCallContext struct {
	AssistantMessage AssistantMessage
	ToolCall         ToolCall
	Args             any
	Result           AgentToolResult
	IsError          bool
	Context          AgentContext
}
type AgentEvent struct {
	Kind           string
	Message        *AgentMessage
	Messages       []AgentMessage
	Aborted        bool
	ToolResults    []ToolResultMessage
	ToolCallID     string
	ToolName       string
	Args           any
	Result         *AgentToolResult
	IsError        bool
	PartialResult  *AgentToolResult
	AssistantEvent *AssistantMessageEvent
	ElapsedMS      uint64
}
type ShouldStopAfterTurnContext struct {
	Message     AssistantMessage
	ToolResults []ToolResultMessage
	Context     AgentContext
	NewMessages []AgentMessage
}
