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
			value, err := host.RunWorkflow(context.Background(), name, input)
			if err != nil {
				return nil, err
			}
			output = value
		} else {
			receipt, err := link.RequestSuccess(map[string]any{"type": "run_workflow", "activeSessionId": target, "name": name, "input": input, "interrupt": interrupt, "continueTurn": continueTurn}, 30*time.Second)
			if err != nil {
				return nil, err
			}
			output = receipt
			if wait {
				fields, _ := receipt.(map[string]any)
				runID, ok := fields["runId"].(string)
				if !ok {
					return nil, fmt.Errorf("workflow start returned no run id")
				}
				for {
					reply, err := link.RequestSuccess(map[string]any{"type": "get_workflow_run", "activeSessionId": target, "runId": runID}, 30*time.Second)
					if err != nil {
						return nil, err
					}
					status, _ := reply.(map[string]any)
					state, _ := status["state"].(string)
					if state == "completed" {
						value, ok := status["output"]
						if !ok {
							return nil, fmt.Errorf("completed workflow returned no output")
						}
						output = value
						break
					}
					if state == "failed" {
						message, ok := status["error"].(string)
						if !ok {
							message = "workflow failed"
						}
						return nil, errors.New(message)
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
		reply, err := link.RequestSuccess(map[string]any{"type": "get_workflow_run", "activeSessionId": target, "runId": runID}, 30*time.Second)
		if err != nil {
			return nil, err
		}
		return json.Marshal(reply)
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
