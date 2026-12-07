package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// LoadWorkflow resolves a workflow using the session's project and user scopes.
func (e *AgentSessionEngine) LoadWorkflow(name string) (core.Workflow, error) {
	return core.LoadWorkflow(e.CWD(), e.config.AgentDir, name)
}

// ListWorkflowNames returns workflow names visible to this session.
func (e *AgentSessionEngine) ListWorkflowNames() ([]string, error) {
	return core.ListWorkflows(e.CWD(), e.config.AgentDir)
}

// registerWorkflowHostHandlers serves the kernel's rlm.workflows.* requests where this engine
// has an RLM subagent host.
func (e *AgentSessionEngine) registerWorkflowHostHandlers(handlers *core.HostRequestHandlers, active string) {
	host := e.children
	if host == nil {
		return
	}
	link := e.link
	handlers.Register("rlm.workflows.run", func(request core.HostRequestPayload) (json.RawMessage, error) {
		if err := types.ValidateSerdeJSONNumbers(request.Data); err != nil {
			return nil, fmt.Errorf("invalid workflow request number: %w", err)
		}
		var data map[string]any
		decoder := json.NewDecoder(bytes.NewReader(request.Data))
		decoder.UseNumber()
		if err := decoder.Decode(&data); err != nil {
			return nil, err
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			if err == nil {
				return nil, fmt.Errorf("workflow request contains trailing JSON value")
			}
			return nil, err
		}
		name, ok := data["name"].(string)
		if !ok {
			return nil, fmt.Errorf("workflow name must be a string")
		}
		input := data["input"]
		target, hasTarget := data["targetSession"].(string)
		interrupt, _ := data["interrupt"].(bool)
		continueTurn, _ := data["continueTurn"].(bool)
		wait := true
		if value, ok := data["wait"].(bool); ok {
			wait = value
		}
		var output any
		if !hasTarget || target == active {
			var rawRequest struct {
				Input json.RawMessage `json:"input"`
			}
			if err := json.Unmarshal(request.Data, &rawRequest); err != nil {
				return nil, err
			}
			if len(rawRequest.Input) != 0 {
				input = rawRequest.Input
			}
			value, err := host.RunWorkflow(context.Background(), name, input)
			if err != nil {
				return nil, err
			}
			output = value
		} else {
			var rawRequest map[string]json.RawMessage
			if err := json.Unmarshal(request.Data, &rawRequest); err != nil {
				return nil, err
			}
			receipt, err := link.RequestSuccessRaw(map[string]any{"type": "run_workflow", "activeSessionId": target, "name": name, "input": rawRequest["input"], "interrupt": interrupt, "continueTurn": continueTurn}, 30*time.Second)
			if err != nil {
				return nil, err
			}
			output = receipt
			if wait {
				var fields struct {
					RunID string `json:"runId"`
				}
				if err := json.Unmarshal(receipt, &fields); err != nil {
					return nil, err
				}
				runID := fields.RunID
				if runID == "" {
					return nil, fmt.Errorf("workflow start returned no run id")
				}
				for {
					reply, err := link.RequestSuccessRaw(map[string]any{"type": "get_workflow_run", "activeSessionId": target, "runId": runID}, 30*time.Second)
					if err != nil {
						return nil, err
					}
					var status struct {
						State  string          `json:"state"`
						Output json.RawMessage `json:"output"`
						Error  *string         `json:"error"`
					}
					if err := json.Unmarshal(reply, &status); err != nil {
						return nil, err
					}
					state := status.State
					if state == "completed" {
						if status.Output == nil {
							return nil, fmt.Errorf("completed workflow returned no output")
						}
						output = status.Output
						break
					}
					if state == "failed" {
						if status.Error == nil {
							return nil, errors.New("workflow failed")
						}
						return nil, errors.New(*status.Error)
					}
					time.Sleep(500 * time.Millisecond)
				}
			}
		}
		return json.Marshal(map[string]any{"output": output})
	})
	handlers.Register("rlm.workflows.status", func(request core.HostRequestPayload) (json.RawMessage, error) {
		var data map[string]any
		if err := json.Unmarshal(request.Data, &data); err != nil {
			return nil, err
		}
		runID, ok := data["runId"].(string)
		if !ok {
			return nil, fmt.Errorf("workflow run id must be a string")
		}
		target, ok := data["targetSession"].(string)
		if !ok {
			return nil, fmt.Errorf("target session must be a string")
		}
		reply, err := link.RequestSuccessRaw(map[string]any{"type": "get_workflow_run", "activeSessionId": target, "runId": runID}, 30*time.Second)
		if err != nil {
			return nil, err
		}
		if reply == nil {
			return json.RawMessage("null"), nil
		}
		return reply, nil
	})
	cwd, agentDir := e.CWD(), e.config.AgentDir
	handlers.Register("rlm.workflows.list", func(core.HostRequestPayload) (json.RawMessage, error) {
		names, err := core.ListWorkflows(cwd, agentDir)
		if err != nil {
			return nil, err
		}
		if names == nil {
			names = []string{}
		}
		return json.Marshal(map[string]any{"names": names})
	})
	handlers.Register("rlm.workflows.describe", func(request core.HostRequestPayload) (json.RawMessage, error) {
		var data map[string]any
		if err := json.Unmarshal(request.Data, &data); err != nil {
			return nil, err
		}
		name, ok := data["name"].(string)
		if !ok {
			return nil, fmt.Errorf("workflow name must be a string")
		}
		definition, err := core.LoadWorkflow(cwd, agentDir, name)
		if err != nil {
			return nil, err
		}
		return json.Marshal(definition)
	})
	handlers.Register("rlm.workflows.create", func(request core.HostRequestPayload) (json.RawMessage, error) {
		var data struct {
			Definition json.RawMessage `json:"definition"`
			Name       *string         `json:"name"`
		}
		if err := json.Unmarshal(request.Data, &data); err != nil {
			return nil, err
		}
		var definition core.Workflow
		if err := json.Unmarshal(data.Definition, &definition); err != nil {
			return nil, err
		}
		if data.Name == nil {
			return nil, fmt.Errorf("workflow name must be a string")
		}
		if err := core.CreateWorkflow(cwd, *data.Name, definition); err != nil {
			return nil, err
		}
		return json.RawMessage("{}"), nil
	})
}
