package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// WorkflowParentContext is the parent-session state supplied to workflow execution.
type WorkflowParentContext struct {
	Messages      []types.AgentMessage `json:"messages"`
	ThinkingLevel string               `json:"thinkingLevel"`
	ServiceTier   *types.ServiceTier   `json:"serviceTier,omitempty"`
	Model         *[2]string           `json:"model,omitempty"`
}

// LoadWorkflow resolves a workflow using the session's project and user scopes.
func (e *AgentSessionEngine) LoadWorkflow(name string) (core.Workflow, error) {
	return core.LoadWorkflow(e.CWD(), e.config.AgentDir, name)
}

// ListWorkflowNames returns workflow names visible to this session.
func (e *AgentSessionEngine) ListWorkflowNames() ([]string, error) {
	return core.ListWorkflows(e.CWD(), e.config.AgentDir)
}

// BuildWorkflowParentContext rebuilds parent context from the current session branch.
func (e *AgentSessionEngine) BuildWorkflowParentContext(ctx context.Context, spec core.WorkflowContext) (WorkflowParentContext, error) {
	if err := ctx.Err(); err != nil {
		return WorkflowParentContext{}, err
	}
	if !spec.IncludeParentSession {
		return WorkflowParentContext{}, nil
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.Goal.Session == nil {
		return WorkflowParentContext{}, fmt.Errorf("parent session context is unavailable")
	}
	session := handles.Goal.Session
	branch := session.GetBranch(session.GetLeafID())
	entries := make([]types.FileEntry, 0, len(branch))
	for _, entry := range branch {
		if entry != nil {
			entries = append(entries, *entry)
		}
	}
	context := core.BuildSessionContext(entries, session.GetLeafID())
	messages := context.Messages
	if spec.MaxCharacters != nil {
		for len(messages) > 0 {
			encoded, err := json.Marshal(messages)
			if err != nil {
				return WorkflowParentContext{}, fmt.Errorf("encode parent workflow context: %w", err)
			}
			if utf8.RuneCount(encoded) <= *spec.MaxCharacters {
				break
			}
			messages = messages[1:]
		}
	}
	return WorkflowParentContext{Messages: messages, ThinkingLevel: context.ThinkingLevel, ServiceTier: context.ServiceTier, Model: context.Model}, nil
}
