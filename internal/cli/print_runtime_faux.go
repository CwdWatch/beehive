package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func fauxScriptEnv() (map[string]any, error) {
	raw, ok := os.LookupEnv("BEEHIVE_FAUX_SCRIPT")
	if !ok {
		return nil, nil
	}
	var script map[string]any
	if err := json.Unmarshal([]byte(raw), &script); err != nil {
		return nil, fmt.Errorf("invalid BEEHIVE_FAUX_SCRIPT: %w", err)
	}
	if script == nil {
		return nil, fmt.Errorf("invalid BEEHIVE_FAUX_SCRIPT: expected a JSON object")
	}
	return script, nil
}

type FauxChildQueue struct {
	ChildID    string
	Steps      []ai.FauxResponseStep
	RepeatLast bool
}

func buildFauxEngineWith(ctx context.Context, options *RunOptions, script map[string]any, manager *core.SessionManager, _ string, embedding HeadlessEmbedding) (*HeadlessEngine, error) {
	entries, ok := script["responses"].([]any)
	if !ok {
		return nil, fmt.Errorf("BEEHIVE_FAUX_SCRIPT requires a responses array")
	}
	responseSteps, err := fauxResponseSteps(entries)
	if err != nil {
		return nil, err
	}
	reasoning, _ := script["reasoning"].(bool)
	contextWindow := uint64(100_000)
	if number, ok := script["contextWindow"].(float64); ok && number >= 0 && number == float64(uint64(number)) {
		contextWindow = uint64(number)
	}
	api := "faux"
	var childQueue *FauxChildQueue
	switch embedding.Kind {
	case HeadlessEmbeddingChild:
		if embedding.Child != nil {
			if embedding.Child.Lane.Faux != nil {
				childQueue = embedding.Child.Lane.Faux
				api = "faux-" + childQueue.ChildID
			} else if embedding.Child.Lane.Real != nil {
				return nil, fmt.Errorf("a real-provider child builds through the headless builder")
			}
		}
	case HeadlessEmbeddingRoot, HeadlessEmbeddingRPC:
	default:
		return nil, fmt.Errorf("unknown headless embedding kind")
	}
	modelName := "Faux Model"
	maxTokens := uint64(4_096)
	provider := "faux"
	registration := ai.RegisterFauxProvider(ai.RegisterFauxProviderOptions{
		API: &api, Provider: &provider,
		Models: []ai.FauxModelDefinition{{
			ID: "faux-1", Name: &modelName, Reasoning: &reasoning,
			Input: []types.ModelInput{types.ModelInputText}, ContextWindow: &contextWindow, MaxTokens: &maxTokens,
		}},
	})
	if childQueue != nil {
		registration.SetResponses(childQueue.Steps)
		registration.SetRepeatLastResponse(childQueue.RepeatLast)
	} else {
		registration.SetResponses(responseSteps)
		repeatLast, _ := script["repeatLastResponse"].(bool)
		registration.SetRepeatLastResponse(repeatLast)
	}
	model := registration.GetModel()
	var requestedThinking types.ModelThinkingLevel
	if embedding.Kind == HeadlessEmbeddingChild && embedding.Child != nil {
		requestedThinking = embedding.Child.Thinking
	} else {
		requestedThinking = "medium"
		if options.Config.Thinking != nil {
			requestedThinking = types.ModelThinkingLevel(*options.Config.Thinking)
		}
		requestedThinking = ai.ClampThinkingLevel(&model, requestedThinking)
	}
	agentModel, ok := core.JSONRoundTrip[types.Model, agent.Model](model)
	if !ok {
		return nil, fmt.Errorf("model conversion failed")
	}
	target := &core.ProviderTargetSlot{Value: &core.ProviderTarget{Model: model}}
	fields := headlessEmbeddingFields(embedding)
	var bashWake *core.BashNoticeWake
	if fields.BashWake != nil {
		bashWake = &fields.BashWake
	}
	agentThinking := core.MapThinkingLevel(requestedThinking)
	engine, err := core.CreateSession(ctx, &core.SessionEngineConfig{
		CWD: options.Config.Cwd, AgentDir: options.Config.AgentDir,
		Model: &agentModel, ThinkingLevel: &agentThinking, StreamFn: core.SwitchableStreamFn(target),
		CustomSystemPrompt: options.Config.SystemPrompt, PromptGuidelines: options.Config.AppendSystemPrompt,
		SessionManager: manager, ExtraHostHandlers: fields.ExtraHostHandlers, RlmSubagentHost: fields.RlmSubagentHost,
		RlmDepth: fields.RlmDepth, FactoryChild: fields.FactoryChild, Daemonless: true, ModelInfo: &model,
		BashNoticeWake: bashWake, OnBackgroundWorkSettled: fields.BashWake,
		OnLateSentAgentMessage: fields.OnLateSentAgentMessage, KernelReadyGate: fields.KernelReadyGate,
	})
	if err != nil {
		return nil, err
	}
	return &HeadlessEngine{Engine: engine, Model: model, ProviderTarget: target, RPCBashWake: fields.RPCBashWake}, nil
}

func fauxResponseSteps(entries []any) ([]ai.FauxResponseStep, error) {
	steps := make([]ai.FauxResponseStep, 0, len(entries))
	for _, entry := range entries {
		switch value := entry.(type) {
		case string:
			steps = append(steps, ai.FauxAssistantMessageStep(ai.FauxAssistantTextMessage(value, ai.FauxAssistantMessageOptions{})))
		case map[string]any:
			if usePrompt, _ := value["systemPrompt"].(bool); usePrompt {
				steps = append(steps, ai.FauxResponseStep{Factory: func(context ai.Context, _ *ai.StreamOptions, _ uint64, _ ai.Model) (types.AssistantMessage, error) {
					prompt := ""
					if context.SystemPrompt != nil {
						prompt = *context.SystemPrompt
					}
					return ai.FauxAssistantTextMessage(prompt, ai.FauxAssistantMessageOptions{}), nil
				}})
				continue
			}
			raw, err := json.Marshal(map[string]any{"responses": []any{entry}})
			if err != nil {
				return nil, err
			}
			parsed, err := ai.ParseFauxScript(raw)
			if err != nil {
				return nil, err
			}
			if len(parsed.Responses) == 0 {
				return nil, fmt.Errorf("an object entry did not parse into a response step")
			}
			steps = append(steps, parsed.Responses[0])
		default:
			steps = append(steps, ai.FauxAssistantMessageStep(ai.FauxAssistantTextMessage("", ai.FauxAssistantMessageOptions{})))
		}
	}
	return steps, nil
}
