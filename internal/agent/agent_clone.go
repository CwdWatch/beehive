package agent

// CloneWithOptions creates an independent agent from the receiver's current conversation state
// and stored configuration. Non-zero fields in overrides replace the stored configuration; the
// current state is used as the initial state unless an initial-state field is overridden.
func (a *Agent) CloneWithOptions(overrides AgentOptions) *Agent {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	options := a.options
	state := cloneSnapshot(a.state)
	continuation := a.continuation
	messageEndTransform := a.messageEndTransform
	steeringMode := a.steering.mode
	followUpMode := a.followUp.mode
	var modelOverride *AgentModelOverride
	if a.override != nil {
		value := *a.override
		modelOverride = &value
	}
	a.mu.Unlock()

	systemPrompt := state.SystemPrompt
	model := state.Model
	thinkingLevel := state.ThinkingLevel
	options.InitialState = AgentInitialState{
		SystemPrompt:  &systemPrompt,
		Model:         &model,
		ThinkingLevel: &thinkingLevel,
		Tools:         append([]AgentTool(nil), state.Tools...),
		Messages:      append([]AgentMessage(nil), state.Messages...),
	}
	if overrides.InitialState.SystemPrompt != nil {
		value := *overrides.InitialState.SystemPrompt
		options.InitialState.SystemPrompt = &value
	}
	if overrides.InitialState.Model != nil {
		value := *overrides.InitialState.Model
		options.InitialState.Model = &value
	}
	if overrides.InitialState.ThinkingLevel != nil {
		value := *overrides.InitialState.ThinkingLevel
		options.InitialState.ThinkingLevel = &value
	}
	if overrides.InitialState.Tools != nil {
		options.InitialState.Tools = append([]AgentTool(nil), overrides.InitialState.Tools...)
	}
	if overrides.InitialState.Messages != nil {
		options.InitialState.Messages = append([]AgentMessage(nil), overrides.InitialState.Messages...)
	}
	if overrides.ConvertToLlm != nil {
		options.ConvertToLlm = overrides.ConvertToLlm
	}
	if overrides.TransformContext != nil {
		options.TransformContext = overrides.TransformContext
	}
	if overrides.StreamFn != nil {
		options.StreamFn = overrides.StreamFn
	}
	if overrides.GetApiKey != nil {
		options.GetApiKey = overrides.GetApiKey
	}
	if overrides.BeforeToolCall != nil {
		options.BeforeToolCall = overrides.BeforeToolCall
	}
	if overrides.AfterToolCall != nil {
		options.AfterToolCall = overrides.AfterToolCall
	}
	if overrides.ShouldStopAfterTurn != nil {
		options.ShouldStopAfterTurn = overrides.ShouldStopAfterTurn
	}
	if overrides.ShouldStopBeforeTurn != nil {
		options.ShouldStopBeforeTurn = overrides.ShouldStopBeforeTurn
	}
	if overrides.GetContinuationMessages != nil {
		options.GetContinuationMessages = overrides.GetContinuationMessages
	}
	if overrides.ToolResultLanding != nil {
		options.ToolResultLanding = overrides.ToolResultLanding
	}
	if overrides.MessageHistoryChanged != nil {
		options.MessageHistoryChanged = overrides.MessageHistoryChanged
	}
	if overrides.SteeringMode != nil {
		value := *overrides.SteeringMode
		options.SteeringMode = &value
	} else {
		options.SteeringMode = &steeringMode
	}
	if overrides.FollowUpMode != nil {
		value := *overrides.FollowUpMode
		options.FollowUpMode = &value
	} else {
		options.FollowUpMode = &followUpMode
	}
	if overrides.SessionID != nil {
		value := *overrides.SessionID
		options.SessionID = &value
	}
	if overrides.Transport != nil {
		value := *overrides.Transport
		options.Transport = &value
	}
	if overrides.ServiceTier != nil {
		value := *overrides.ServiceTier
		options.ServiceTier = &value
	}
	if overrides.ToolExecution != nil {
		value := *overrides.ToolExecution
		options.ToolExecution = &value
	}
	if overrides.ToolProgress != nil {
		value := *overrides.ToolProgress
		options.ToolProgress = &value
	}
	if options.SteeringMode != nil {
		value := *options.SteeringMode
		options.SteeringMode = &value
	}
	if options.FollowUpMode != nil {
		value := *options.FollowUpMode
		options.FollowUpMode = &value
	}
	if options.SessionID != nil {
		value := *options.SessionID
		options.SessionID = &value
	}
	if options.Transport != nil {
		value := *options.Transport
		options.Transport = &value
	}
	if options.ServiceTier != nil {
		value := *options.ServiceTier
		options.ServiceTier = &value
	}
	if options.ToolExecution != nil {
		value := *options.ToolExecution
		options.ToolExecution = &value
	}
	if options.ToolProgress != nil {
		value := *options.ToolProgress
		options.ToolProgress = &value
	}
	cloned := NewAgent(options)
	if overrides.GetContinuationMessages != nil {
		continuation = overrides.GetContinuationMessages
	}
	cloned.continuation = continuation
	cloned.messageEndTransform = messageEndTransform
	cloned.override = modelOverride
	return cloned
}
