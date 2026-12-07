package daemon

import (
	"context"
	"math"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// RPCState contains the connection-scoped state shared by concurrent command handlers.
type RPCState struct {
	Session       *RPCSession
	Writer        *LineWriter
	CWD           string
	AgentDir      string
	Compacting    atomic.Int64
	AutonomousMu  sync.Mutex
	Autonomous    core.AutonomousRuntimeState
	LastGoalMu    sync.Mutex
	LastGoal      types.GoalState
	QueuePumpMu   sync.Mutex
	PumpSuspended atomic.Bool
	ModelOps      sync.Mutex
	SessionOps    sync.Mutex
}

type rpcSessionActions struct {
	QueuedCount int               `json:"queuedCount"`
	Steering    []string          `json:"steering"`
	FollowUps   []string          `json:"followUps"`
	Active      map[string]string `json:"active,omitempty"`
}

func rpcSessionActionsSnapshot(instance *agent.Agent, state agent.AgentStateSnapshot) rpcSessionActions {
	steering := instance.SteeringPreviews()
	followUps := instance.FollowUpPreviews()
	snapshot := rpcSessionActions{QueuedCount: len(steering) + len(followUps), Steering: steering, FollowUps: followUps}
	if state.IsStreaming {
		snapshot.Active = map[string]string{"kind": "turn", "phase": "running"}
	}
	return snapshot
}

func rpcQueueModeWireName(mode agent.QueueMode) (string, bool) {
	switch mode {
	case agent.QueueAll:
		return "all", true
	case agent.QueueOneAtATime:
		return "one-at-a-time", true
	default:
		return "", false
	}
}

// RPCCompactionFrame builds the requested-compaction event, omitting optional
// fields when their Rust RPC counterparts would omit them.
func RPCCompactionFrame(kind string, instructions *string, result any) map[string]any {
	frame := map[string]any{"type": kind, "reason": "requested"}
	if kind == "compaction_start" {
		if instructions != nil {
			frame["customInstructions"] = *instructions
		}
		return frame
	}
	if result != nil {
		frame["result"] = result
	}
	frame["aborted"] = false
	frame["willRetry"] = false

	if instructions != nil {
		frame["customInstructions"] = *instructions
	}
	return frame
}

// handleRPCCommand dispatches commands to their owning RPC handlers.
func handleRPCCommand(ctx context.Context, state *RPCState, command RPCCommand) map[string]any {
	switch command.Command {
	case "prompt", "steer", "follow_up":
		if response, handled := rpcPromptCommand(ctx, state, command); handled {
			return response
		}
	case "abort":
		handle, release := state.Session.HandleLease()
		handle.Engine.Session.Agent.Abort()
		release()
		state.PumpSuspended.Store(true)
		return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{})
	case "new_session":
		return rpcNewSession(ctx, state, command)
	case "get_state":
		return rpcGetState(state, command)
	case "set_model", "cycle_model", "get_available_models", "set_thinking_level", "cycle_thinking_level", "set_steering_mode", "set_follow_up_mode":
		if response, handled := rpcModelCommand(ctx, state, command); handled {
			return response
		}
	case "compact":
		return rpcCompact(ctx, state, command)
	case "refine":
		return rpcRefine(ctx, state, command)
	case "set_auto_compaction":
		return rpcSetAutoCompaction(state, command)
	case "set_auto_retry":
		return rpcSetAutoRetry(state, command)
	case "abort_retry":
		return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{})
	default:
		if response, handled := rpcSessionCommand(ctx, state, command); handled {
			return response
		}
	}
	return RPCError(command.ID, command.HasID, command.Command, "Unknown command")
}

func rpcNewSession(ctx context.Context, state *RPCState, command RPCCommand) map[string]any {
	unlock := state.Session.ReplacementLease()
	handle, release := state.Session.HandleLease()
	cwd := handle.Engine.Session.Session.GetCWD()
	release()
	request := RPCEngineRequest{Kind: "new", CWD: &cwd}
	if parent, ok := command.Payload["parentSession"].(string); ok {
		request.ParentSession = &parent
	}
	err := state.Session.ReplaceLocked(ctx, request)
	unlock()
	if err != nil {
		handle, release := state.Session.HandleLease()
		engine := handle.Engine
		release()
		resumeRPCQueuePump(state)
		kickRPCQueuePump(ctx, state, engine)
		return RPCError(command.ID, command.HasID, command.Command, err.Error())
	}
	resumeRPCQueuePump(state)
	return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{Present: true, Value: map[string]any{"cancelled": false}})
}

type rpcModelCost struct {
	Input      rpcModelCostFloat `json:"input"`
	Output     rpcModelCostFloat `json:"output"`
	CacheRead  rpcModelCostFloat `json:"cacheRead"`
	CacheWrite rpcModelCostFloat `json:"cacheWrite"`
	Total      rpcModelCostFloat `json:"total"`
}

type rpcModelCostFloat float64

func (n rpcModelCostFloat) MarshalJSON() ([]byte, error) {
	value := float64(n)
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return []byte("null"), nil
	}
	return []byte(types.FormatSerdeJSONFloat(value)), nil
}

func rpcGetState(state *RPCState, command RPCCommand) map[string]any {
	handle, release := state.Session.HandleLease()
	defer release()
	engine, instance, manager := handle.Engine, handle.Engine.Session.Agent, handle.Engine.Session.Session
	stateSnapshot := instance.State()
	mode, _ := rpcQueueModeWireName(instance.SteeringMode())
	followMode, _ := rpcQueueModeWireName(instance.FollowUpMode())
	data := map[string]any{"thinkingLevel": stateSnapshot.ThinkingLevel, "isStreaming": stateSnapshot.IsStreaming, "isCompacting": state.Compacting.Load() > 0, "steeringMode": mode, "followUpMode": followMode, "sessionId": manager.GetSessionID(), "autoCompactionEnabled": engine.Session.AutoCompactionEnabled(), "messageCount": len(stateSnapshot.Messages), "sessionActions": rpcSessionActionsSnapshot(instance, stateSnapshot), "goal": engine.GoalDriver.StateWithCreationElapsed()}
	// bh-agent's Rust Model serializes this field as base_url, unlike the
	// provider model's baseUrl wire field.
	model := stateSnapshot.Model
	data["model"] = struct {
		ID                string       `json:"id"`
		Name              string       `json:"name"`
		API               string       `json:"api"`
		Provider          string       `json:"provider"`
		BaseURL           string       `json:"base_url"`
		Reasoning         bool         `json:"reasoning"`
		Cost              rpcModelCost `json:"cost"`
		ContextWindow     uint64       `json:"contextWindow"`
		MaxTokens         uint64       `json:"maxTokens"`
		MaxTokensExplicit bool         `json:"maxTokensExplicit,omitempty"`
	}{ID: model.ID, Name: model.Name, API: model.API, Provider: model.Provider, BaseURL: model.BaseURL, Reasoning: model.Reasoning, Cost: rpcModelCost{rpcModelCostFloat(model.Cost.Input), rpcModelCostFloat(model.Cost.Output), rpcModelCostFloat(model.Cost.CacheRead), rpcModelCostFloat(model.Cost.CacheWrite), rpcModelCostFloat(model.Cost.Total)}, ContextWindow: model.ContextWindow, MaxTokens: model.MaxTokens, MaxTokensExplicit: model.MaxTokensExplicit}
	if file := manager.GetSessionFile(); file != nil {
		data["sessionFile"] = *file
	}
	if name := manager.GetSessionName(); name != nil {
		data["sessionName"] = *name
	}
	return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{Present: true, Value: data})
}

func rpcCompact(ctx context.Context, state *RPCState, command RPCCommand) map[string]any {
	handle, release := state.Session.HandleLease()
	defer release()
	var instructions *string
	if value, ok := command.Payload["customInstructions"].(string); ok {
		instructions = &value
	}
	state.Compacting.Add(1)
	handle.Engine.Session.Agent.Abort()
	_ = handle.Engine.Session.Agent.WaitForIdle(ctx)
	state.SessionOps.Lock()
	state.Session.WriteConnectionOutput(RPCCompactionFrame("compaction_start", instructions, nil))
	state.Writer.DrainBounded()
	outcome, err := handle.Engine.Session.Compact(instructions, handle.Model, handle.APIKey, nil)
	state.SessionOps.Unlock()
	state.Compacting.Add(-1)
	resumeRPCQueuePump(state)
	kickRPCQueuePump(ctx, state, handle.Engine)
	if err != nil {
		state.Session.WriteConnectionOutput(RPCCompactionFrame("compaction_end", instructions, nil))
		return RPCError(command.ID, command.HasID, command.Command, err.Error())
	}
	if outcome.Run == nil {
		state.Session.WriteConnectionOutput(RPCCompactionFrame("compaction_end", instructions, nil))
		return RPCError(command.ID, command.HasID, command.Command, outcome.Skipped)
	}
	result := outcome.Run.Result
	state.Session.WriteConnectionOutput(RPCCompactionFrame("compaction_end", instructions, result))
	return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{Present: true, Value: result})
}

func rpcRefine(ctx context.Context, state *RPCState, command RPCCommand) map[string]any {
	admit := state.Session.AdmissionLease()
	handle, releaseHandle := state.Session.HandleLease()
	options := core.RefineOptions{}
	options.Global, _ = command.Payload["global"].(bool)
	options.Group, _ = command.Payload["group"].(bool)
	if value, ok := command.Payload["instructions"].(string); ok {
		options.Instructions = &value
	}
	if value, ok := command.Payload["rollbackId"].(string); ok {
		options.RollbackID = &value
	}
	pending := handle.Engine.Session.StartRPCRefinement(options, handle.Model, handle.APIKey)
	releaseHandle()
	admit()
	select {
	case <-ctx.Done():
		return RPCError(command.ID, command.HasID, command.Command, ctx.Err().Error())
	case result := <-pending:
		if result.Err != nil {
			return RPCError(command.ID, command.HasID, command.Command, result.Err.Error())
		}
		return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{Present: true, Value: result.Value.Result})
	}
}

func rpcSetAutoCompaction(state *RPCState, command RPCCommand) map[string]any {
	handle, release := state.Session.HandleLease()
	defer release()
	enabled, ok := command.Payload["enabled"].(bool)
	if !ok {
		return RPCError(command.ID, command.HasID, command.Command, "set_auto_compaction requires enabled")
	}
	handle.Engine.Session.SetAutoCompactionEnabled(enabled)
	return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{})
}

// resumeRPCQueuePump re-enables delivery after abort or a context rebuild.
func resumeRPCQueuePump(state *RPCState) { state.PumpSuspended.Store(false) }

// kickRPCQueuePump serializes delivery of queued input and drains one turn at a time.
func kickRPCQueuePump(ctx context.Context, state *RPCState, engine *core.SessionEngine) {
	generation := state.Session.PumpGeneration()
	go func() {
		state.QueuePumpMu.Lock()
		defer state.QueuePumpMu.Unlock()
		if state.Session.PumpGeneration() != generation || state.Session.ShutdownFired() || state.Session.IsReplacing() || !state.Session.EngineIsLive(engine) {
			return
		}
		instance := engine.Session.Agent
		for {
			if ctx.Err() != nil || state.Session.PumpGeneration() != generation || state.Session.ShutdownFired() || state.Session.IsReplacing() || !state.Session.EngineIsLive(engine) {
				return
			}
			if state.PumpSuspended.Load() || state.Compacting.Load() > 0 {
				return
			}
			if err := instance.WaitForIdle(ctx); err != nil {
				return
			}
			if state.Compacting.Load() > 0 || state.PumpSuspended.Load() {
				return
			}
			if !instance.HasQueuedMessages() {
				return
			}
			if err := instance.ContinueRun(ctx); err != nil {
				return
			}
		}
	}()
}

// serveBackgroundBashWakes routes asynchronous bash completions back through
// the same queued-work pump used by client commands.
func serveBackgroundBashWakes(ctx context.Context, state *RPCState) {
	go func() {
		for {
			handle, release := state.Session.HandleLease()
			if handle == nil {
				release()
				return
			}
			wake, engine := handle.BashWake, handle.Engine
			release()
			if wake == nil || engine == nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-wake:
				if engine.Session.Agent.HasQueuedMessages() {
					kickRPCQueuePump(ctx, state, engine)
				}
			}
		}
	}()
}

func rpcSetAutoRetry(state *RPCState, command RPCCommand) map[string]any {
	enabled, ok := command.Payload["enabled"].(bool)
	if !ok {
		return RPCError(command.ID, command.HasID, command.Command, "set_auto_retry requires enabled")
	}
	handle, release := state.Session.HandleLease()
	cwd := handle.Engine.Session.Session.GetCWD()
	release()
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, state.AgentDir))
	if err := settings.SetRetryEnabled(enabled); err != nil {
		return RPCError(command.ID, command.HasID, command.Command, err.Error())
	}
	return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{})
}
