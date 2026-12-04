package daemon

import (
	"context"
	"encoding/json"
	"fmt"
)

// StateGetterCallbacks supplies worker/engine integrations while keeping the
// response shaping and getter behavior independent of worker implementation.
type StateGetterCallbacks struct {
	RequireCreated    func(command string) error
	ConnectionState   func() (json.RawMessage, error)
	RLMChildren       func(context.Context) ([]json.RawMessage, error)
	ContextTree       func(context.Context) (json.RawMessage, error)
	Commands          func(context.Context) (json.RawMessage, error)
	ResourceSnapshot  func(context.Context) (json.RawMessage, error)
	SessionContext    func() (json.RawMessage, error)
	SystemPrompt      func(context.Context) (string, error)
	PromptSegments    func(context.Context, json.RawMessage) (json.RawMessage, error)
	ToolDefinition    func(context.Context, string) (json.RawMessage, bool, error)
	RLMMaxDepthStatus func() (json.RawMessage, error)
	AvailableModels   func() (json.RawMessage, error)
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
func (g StateGetterCallbacks) GetConnectionState() StateGetterResponse {
	const c = "get_connection_state"
	if e := g.ready(c); e != nil {
		return getterResponse(c, nil, e)
	}
	if g.ConnectionState == nil {
		return getterResponse(c, nil, fmt.Errorf("connection state unavailable"))
	}
	raw, e := g.ConnectionState()
	if e != nil {
		return getterResponse(c, nil, e)
	}
	var obj map[string]json.RawMessage
	if e = json.Unmarshal(raw, &obj); e != nil {
		return getterResponse(c, nil, e)
	}
	obj["heartbeat"] = json.RawMessage("null")
	return getterResponse(c, obj, nil)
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
	if g.ContextTree == nil {
		return getterResponse(c, nil, fmt.Errorf("context tree unavailable"))
	}
	raw, e := g.ContextTree(ctx)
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
	if g.PromptSegments == nil {
		return getterResponse(c, nil, fmt.Errorf("prompt segments unavailable"))
	}
	r, e := g.PromptSegments(ctx, edit)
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
