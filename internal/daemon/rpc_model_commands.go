package daemon

import (
	"context"
	"fmt"
	"log"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func rpcModelCommand(ctx context.Context, state *RPCState, command RPCCommand) (map[string]any, bool) {
	_ = ctx
	name, payload := command.Command, command.Payload
	fail := func(message string) (map[string]any, bool) {
		return RPCError(command.ID, command.HasID, name, message), true
	}
	ok := func(data RPCResponseData) (map[string]any, bool) {
		return RPCSuccess(command.ID, command.HasID, name, data), true
	}
	if name != "set_model" && name != "cycle_model" && name != "get_available_models" && name != "set_thinking_level" && name != "cycle_thinking_level" && name != "set_steering_mode" && name != "set_follow_up_mode" {
		return nil, false
	}
	if state == nil {
		return fail("RPC session has no live engine")
	}
	if name == "get_available_models" {
		registry := core.NewFileModelRegistry(core.NewFileAuthStorage(state.AgentDir, nil), state.AgentDir+"/models.json")
		return ok(RPCResponseData{Present: true, Value: map[string]any{"models": registry.RefreshAvailableModels()}})
	}
	if state.Session == nil {
		return fail("RPC session has no live engine")
	}
	state.ModelOps.Lock()
	defer state.ModelOps.Unlock()
	var handle *RPCEngineHandle
	var releaseHandle func()
	if name == "set_model" || name == "cycle_model" || name == "set_thinking_level" || name == "cycle_thinking_level" {
		releaseAdmission := state.Session.AdmissionLease()
		defer releaseAdmission()
		handle, releaseHandle = state.Session.HandleMutLease()
	} else {
		handle, releaseHandle = state.Session.HandleLease()
	}
	if handle == nil || handle.Engine == nil {
		releaseHandle()
		return fail("RPC session has no live engine")
	}
	defer releaseHandle()
	engine := handle.Engine
	agentLoop := engine.Session.Agent
	if agentLoop == nil {
		return fail("RPC session has no live engine")
	}
	registry := func() *core.ModelRegistry {
		return core.NewFileModelRegistry(core.NewFileAuthStorage(state.AgentDir, nil), state.AgentDir+"/models.json")
	}
	settings := func() *core.SettingsManager { return core.CreateSettingsManager(state.CWD, state.AgentDir) }
	switch name {
	case "set_model", "cycle_model":
		reg := registry()
		available := reg.GetAvailable()
		var selected *types.Model
		if name == "set_model" {
			provider, pOk := payload["provider"].(string)
			modelID, mOk := payload["modelId"].(string)
			if !pOk {
				return fail("set_model requires a provider")
			}
			if !mOk {
				return fail("set_model requires a modelId")
			}
			for i := range available {
				if available[i].Provider == provider && available[i].ID == modelID {
					selected = &available[i]
					break
				}
			}
			if selected == nil {
				return fail(fmt.Sprintf("Model not found: %s/%s", provider, modelID))
			}
		} else {
			if len(available) <= 1 {
				return ok(RPCResponseData{Present: true, Value: nil})
			}
			current := handle.Model
			index := 0
			for i := range available {
				if available[i].Provider == current.Provider && available[i].ID == current.ID {
					index = (i + 1) % len(available)
					break
				}
			}
			selected = &available[index]
		}
		resolved := reg.GetAPIKeyAndHeaders(selected, selected.Headers)
		if !resolved.OK {
			if resolved.Error != nil {
				return fail(*resolved.Error)
			}
			return fail("Model is not available: no credentials resolved")
		}
		// Install target and update loop model while the RPC model-operation gate is held.
		handle.ProviderTarget.Lock()
		handle.ProviderTarget.Value = &core.ProviderTarget{APIKey: resolved.APIKey, Model: *selected, Headers: resolved.Headers}
		handle.ProviderTarget.Unlock()
		stateModel := *selected
		currentLevel := types.ModelThinkingLevel(agentLoop.State().ThinkingLevel)
		clamped := types.ClampThinkingLevel(&stateModel, currentLevel)
		_ = engine.Session.SetModelAndThinkingLevel(&stateModel, selected.Provider, selected.ID, core.MapThinkingLevel(clamped))
		engine.UpdateModelFacts(&stateModel)
		handle.Model = stateModel
		handle.APIKey = resolved.APIKey
		if err := settings().SetDefaultModelAndProvider(selected.Provider, selected.ID); err != nil {
			return fail(err.Error())
		}
		if name == "set_model" {
			return ok(RPCResponseData{Present: true, Value: *selected})
		}
		return ok(RPCResponseData{Present: true, Value: map[string]any{"model": *selected, "thinkingLevel": agentLoop.State().ThinkingLevel, "isScoped": false}})
	case "set_thinking_level", "cycle_thinking_level":
		var next types.ModelThinkingLevel
		model := handle.Model
		if name == "set_thinking_level" {
			level, valid := payload["level"].(string)
			if !valid {
				return fail("Invalid thinking level: expected a string")
			}
			parsed, err := ParseThinkingLevel(level)
			if err != nil {
				return fail(err.Error())
			}
			next = types.ModelThinkingLevel(parsed)
		} else {
			if !model.Reasoning {
				return ok(RPCResponseData{Present: true, Value: nil})
			}
			levels := types.GetSupportedThinkingLevels(&model)
			if len(levels) == 0 {
				return ok(RPCResponseData{Present: true, Value: nil})
			}
			current := types.ModelThinkingLevel(agentLoop.State().ThinkingLevel)
			next = levels[0]
			for i, level := range levels {
				if level == current {
					next = levels[(i+1)%len(levels)]
					break
				}
			}
		}
		next = types.ClampThinkingLevel(&model, next)
		previous := agentLoop.State().ThinkingLevel
		agentLoop.SetThinkingLevel(core.MapThinkingLevel(next))
		wire := agentLoop.State().ThinkingLevel
		changed := wire != previous
		if changed {
			if _, err := engine.Session.Session.AppendThinkingLevelChange(string(wire)); err != nil {
				log.Printf("beehive: thinking level row not persisted: %v", err)
			}
			if model.Reasoning || next != types.ThinkingLevelOff {
				if err := settings().SetDefaultThinkingLevel(core.ThinkingLevelSetting(next)); err != nil {
					return fail(err.Error())
				}
			}
			state.Session.WriteConnectionOutput(map[string]any{"type": "thinking_level_changed", "level": wire})
		}
		if name == "cycle_thinking_level" {
			return ok(RPCResponseData{Present: true, Value: map[string]any{"level": next.WireName()}})
		}
		return ok(RPCResponseData{})
	case "set_steering_mode", "set_follow_up_mode":
		mode, valid := payload["mode"].(string)
		if !valid {
			return fail(name + " requires a mode")
		}
		var queue agent.QueueMode
		var setting core.QueueModeSetting
		switch mode {
		case "all":
			queue = agent.QueueAll
			setting = core.QueueModeAll
		case "one-at-a-time":
			queue = agent.QueueOneAtATime
			setting = core.QueueModeOneAtATime
		default:
			return fail(fmt.Sprintf("Invalid queue mode %q. Valid values: all, one-at-a-time", mode))
		}
		if name == "set_steering_mode" {
			agentLoop.SetSteeringMode(queue)
			if err := settings().SetSteeringMode(setting); err != nil {
				return fail(err.Error())
			}
		} else {
			agentLoop.SetFollowUpMode(queue)
			if err := settings().SetFollowUpMode(setting); err != nil {
				return fail(err.Error())
			}
		}
		return ok(RPCResponseData{})
	}
	return nil, false
}
