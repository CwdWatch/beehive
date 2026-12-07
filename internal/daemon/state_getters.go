package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/csmoke66/beehive/internal/types"
)

// ConnectionStateInputs are captured under one worker-core snapshot and
// assembled into the wire object here, rather than delegated as finished JSON.
type ConnectionStateInputs struct {
	Values                  map[string]json.RawMessage
	Model                   json.RawMessage
	ThinkingLevel           string
	AvailableThinkingLevels []string
	IsBashRunning           bool
	Goal                    json.RawMessage
	ContextUsage            json.RawMessage
}

type connectionState map[string]json.RawMessage

func (state connectionState) MarshalJSON() ([]byte, error) {
	order := []string{"activeSessionId", "cwd", "model", "thinkingLevel", "serviceTier", "availableThinkingLevels", "isStreaming", "isCompacting", "isBashRunning", "retryAttempt", "steeringMode", "followUpMode", "sessionFile", "sessionId", "sessionName", "sessionDir", "leafId", "autoCompactionEnabled", "messageCount", "sessionActions", "compactionCount", "goal", "scopedModels", "activeToolNames", "contextUsage"}
	object := types.NewOrderedObject()
	for _, key := range order {
		if value, ok := state[key]; ok {
			object.Set(key, value)
		}
	}
	var extra []string
	for key := range state {
		if _, ok := object.Values[key]; !ok {
			extra = append(extra, key)
		}
	}
	sort.Strings(extra)
	for _, key := range extra {
		object.Set(key, state[key])
	}
	return object.MarshalJSON()
}

func assembleConnectionState(in ConnectionStateInputs) connectionState {
	out := make(connectionState, len(in.Values)+7)
	for key, value := range in.Values {
		out[key] = value
	}
	if _, ok := out["leafId"]; !ok {
		out["leafId"] = json.RawMessage("null")
	}
	put := func(key string, value any) {
		if raw, err := json.Marshal(value); err == nil {
			out[key] = raw
		}
	}
	if len(in.Model) > 0 {
		out["model"] = in.Model
	}
	if in.ThinkingLevel != "" {
		put("thinkingLevel", in.ThinkingLevel)
	}
	if in.AvailableThinkingLevels != nil {
		put("availableThinkingLevels", in.AvailableThinkingLevels)
	}
	put("isBashRunning", in.IsBashRunning)
	if len(in.Goal) > 0 {
		out["goal"] = in.Goal
	}
	if len(in.ContextUsage) > 0 {
		out["contextUsage"] = in.ContextUsage
	}
	return out
}

// ContextTreeInputs carries the inputs needed to compute the root usage and
// assemble the tree. The cache owns child-walk freshness; its serve callback
// overlays live child identity/status on cached child bodies.
type ContextTreeInputs struct {
	Label          string
	SessionID      *string
	ContextUsage   json.RawMessage
	Branch         []SessionEntry
	AllEntries     []SessionEntry
	BoundaryModel  *usageModelKey
	ModelMetadata  json.RawMessage
	ChildSnapshots []json.RawMessage
	ServeChildren  func(*string, []json.RawMessage) []json.RawMessage
	PokeRefresh    func()
}

func assembleContextTree(in ContextTreeInputs) (json.RawMessage, error) {
	own, total := ComputeOwnAndTotalUsage(in.Branch, in.AllEntries)
	root := map[string]any{"id": "root", "label": in.Label, "status": "active", "ownUsage": own, "totalUsage": total, "children": []json.RawMessage{}}
	if in.ContextUsage != nil {
		root["contextUsage"] = in.ContextUsage
	}
	if in.ModelMetadata != nil {
		var model map[string]json.RawMessage
		if err := json.Unmarshal(in.ModelMetadata, &model); err != nil {
			return nil, err
		}
		if model["provider"] != nil && model["id"] != nil {
			root["model"] = map[string]json.RawMessage{"provider": model["provider"], "id": model["id"]}
		}
	}
	if buckets := ComputeOwnUsageByModel(in.Branch, in.AllEntries, own, in.BoundaryModel); buckets != nil {
		root["ownUsageByModel"] = buckets
	}
	if in.ServeChildren != nil {
		root["children"] = in.ServeChildren(in.SessionID, in.ChildSnapshots)
	}
	if in.PokeRefresh != nil {
		in.PokeRefresh()
	}
	return json.Marshal(root)
}

// StateGetterCallbacks supplies worker/engine integrations while keeping the
// response shaping and getter behavior independent of worker implementation.
type StateGetterCallbacks struct {
	RequireCreated      func(command string) error
	ConnectionState     func() (ConnectionStateInputs, error)
	ContextTreeInputs   func(context.Context) (ContextTreeInputs, error)
	RLMChildren         func(context.Context) ([]json.RawMessage, error)
	Commands            func(context.Context) (json.RawMessage, error)
	ResourceSnapshot    func(context.Context) (json.RawMessage, error)
	SessionContext      func() (json.RawMessage, error)
	SystemPrompt        func(context.Context) (string, error)
	PromptSegmentsQuery func(context.Context, json.RawMessage) (json.RawMessage, error)
	ToolDefinition      func(context.Context, string) (json.RawMessage, bool, error)
	RLMMaxDepthStatus   func() (json.RawMessage, error)
	AvailableModels     func() (json.RawMessage, error)
}

// StateGetterResponse matches the daemon response envelope used by state reads.
type StateGetterResponse struct {
	Type    string          `json:"type"`
	Command string          `json:"command"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   string          `json:"error,omitempty"`
}

func getterResponse(command string, data any, err error) StateGetterResponse {
	if err != nil {
		return StateGetterResponse{Type: "failure", Command: command, Error: err.Error()}
	}
	raw, marshalErr := json.Marshal(data)
	if marshalErr != nil {
		return StateGetterResponse{Type: "failure", Command: command, Error: fmt.Sprintf("encode response: %v", marshalErr)}
	}
	return StateGetterResponse{Type: "success", Command: command, Data: raw}
}
func (g StateGetterCallbacks) ready(command string) error {
	if g.RequireCreated == nil {
		return fmt.Errorf("session is still initializing")
	}
	return g.RequireCreated(command)
}
func directConnectionState(in ConnectionStateInputs) connectionState {
	state := assembleConnectionState(in)
	state["heartbeat"] = json.RawMessage("null")
	return state
}

func (g StateGetterCallbacks) GetConnectionState() StateGetterResponse {
	const c = "get_connection_state"
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if g.ConnectionState == nil {
		return getterResponse(c, nil, fmt.Errorf("connection state unavailable"))
	}
	inputs, e := g.ConnectionState()
	if e != nil {
		return getterResponse(c, nil, e)
	}
	return getterResponse(c, directConnectionState(inputs), nil)
}
func (g StateGetterCallbacks) GetRLMChildren(ctx context.Context, eventSequence uint64, parentID *string) StateGetterResponse {
	const c = "get_rlm_children"
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if g.RLMChildren == nil {
		return getterResponse(c, nil, fmt.Errorf("RLM children unavailable"))
	}
	rows, e := g.RLMChildren(ctx)
	if e != nil {
		return getterResponse(c, nil, e)
	}
	if parentID != nil {
		for i, row := range rows {
			var child map[string]json.RawMessage
			if json.Unmarshal(row, &child) == nil {
				child["parentId"], _ = json.Marshal(*parentID)
				rows[i], _ = json.Marshal(child)
			}
		}
	}
	return getterResponse(c, map[string]any{"children": rows, "eventSequence": eventSequence}, nil)
}
func (g StateGetterCallbacks) GetContextTree(ctx context.Context) StateGetterResponse {
	const c = "get_context_tree"
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if g.ContextTreeInputs == nil {
		return getterResponse(c, nil, fmt.Errorf("context tree inputs unavailable"))
	}
	inputs, e := g.ContextTreeInputs(ctx)
	if e != nil {
		return getterResponse(c, nil, e)
	}
	raw, e := assembleContextTree(inputs)
	if e != nil {
		return getterResponse(c, nil, e)
	}
	return StateGetterResponse{Type: "success", Command: c, Data: raw}
}
func (g StateGetterCallbacks) GetCommands(ctx context.Context) StateGetterResponse {
	return g.invoke(ctx, "get_commands", g.Commands)
}
func (g StateGetterCallbacks) GetResourceSnapshot(ctx context.Context) StateGetterResponse {
	return g.invoke(ctx, "get_resource_snapshot", g.ResourceSnapshot)
}
func (g StateGetterCallbacks) invoke(ctx context.Context, c string, fn func(context.Context) (json.RawMessage, error)) StateGetterResponse {
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if fn == nil {
		return getterResponse(c, nil, fmt.Errorf("%s unavailable", c))
	}
	r, e := fn(ctx)
	if e != nil {
		return getterResponse(c, nil, e)
	}
	return StateGetterResponse{Type: "success", Command: c, Data: r}
}
func (g StateGetterCallbacks) GetSessionContext() StateGetterResponse {
	const c = "get_session_context"
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if g.SessionContext == nil {
		return getterResponse(c, nil, fmt.Errorf("session context unavailable"))
	}
	r, e := g.SessionContext()
	if e != nil {
		return getterResponse(c, nil, e)
	}
	return StateGetterResponse{Type: "success", Command: c, Data: r}
}
func (g StateGetterCallbacks) GetSystemPrompt(ctx context.Context) StateGetterResponse {
	const c = "get_system_prompt"
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if g.SystemPrompt == nil {
		return getterResponse(c, nil, fmt.Errorf("system prompt unavailable"))
	}
	p, e := g.SystemPrompt(ctx)
	if e != nil {
		return getterResponse(c, nil, e)
	}
	return getterResponse(c, map[string]string{"systemPrompt": p}, nil)
}
func (g StateGetterCallbacks) PromptSegments(ctx context.Context, edit json.RawMessage) StateGetterResponse {
	const c = "session_prompt_segments"
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if g.PromptSegmentsQuery == nil {
		return getterResponse(c, nil, fmt.Errorf("prompt segments unavailable"))
	}
	r, e := g.PromptSegmentsQuery(ctx, edit)
	if e != nil {
		return getterResponse(c, nil, e)
	}
	return StateGetterResponse{Type: "success", Command: c, Data: r}
}
func (g StateGetterCallbacks) GetToolDefinition(ctx context.Context, name string) StateGetterResponse {
	const c = "get_tool_definition"
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if name == "" {
		return getterResponse(c, nil, fmt.Errorf("get_tool_definition requires a name"))
	}
	if g.ToolDefinition == nil {
		return getterResponse(c, nil, fmt.Errorf("tool definition unavailable"))
	}
	r, ok, e := g.ToolDefinition(ctx, name)
	if e != nil {
		return getterResponse(c, nil, e)
	}
	data := map[string]json.RawMessage{}
	if ok {
		data["toolDefinition"] = r
	}
	return getterResponse(c, data, nil)
}
func (g StateGetterCallbacks) GetRLMMaxDepthStatus() StateGetterResponse {
	const c = "get_rlm_max_depth_status"
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if g.RLMMaxDepthStatus == nil {
		return getterResponse(c, nil, fmt.Errorf("RLM max-depth status unavailable"))
	}
	r, e := g.RLMMaxDepthStatus()
	if e != nil {
		return getterResponse(c, nil, e)
	}
	return StateGetterResponse{Type: "success", Command: c, Data: r}
}
func (g StateGetterCallbacks) GetAvailableModels() StateGetterResponse {
	const c = "get_available_models"
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if g.AvailableModels == nil {
		return getterResponse(c, nil, fmt.Errorf("available models unavailable"))
	}
	r, e := g.AvailableModels()
	if e != nil {
		return getterResponse(c, nil, e)
	}
	return StateGetterResponse{Type: "success", Command: c, Data: r}
}
