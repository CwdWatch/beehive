package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
)

type WorkflowMemoryScope string

const (
	WorkflowMemoryLocal  WorkflowMemoryScope = "local"
	WorkflowMemoryGlobal WorkflowMemoryScope = "global"
)

// WorkflowMemoryScopeFromValue validates the local/global scope wire value.
func WorkflowMemoryScopeFromValue(value any) (WorkflowMemoryScope, error) {
	scope, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("workflow memory scope must be \"local\" or \"global\"")
	}
	switch scope {
	case "local":
		return WorkflowMemoryLocal, nil
	case "global":
		return WorkflowMemoryGlobal, nil
	default:
		return "", fmt.Errorf("workflow memory scope must be \"local\" or \"global\"")
	}
}

// WorkflowEffort rejects a requested effort that conflicts with inherited policy.
func WorkflowEffort(requested, inherited *string, field string) (*string, error) {
	if requested != nil {
		level := core.ThinkingLevelSetting(*requested)
		if level.ModelLevel() == "" {
			return nil, fmt.Errorf("invalid workflow %s: %q", field, *requested)
		}
	}
	if requested != nil && inherited != nil && *requested != *inherited {
		return nil, fmt.Errorf("workflow %s conflicts with the caller's child effort policy", field)
	}
	if requested != nil {
		return requested, nil
	}
	return inherited, nil
}

// WorkflowTurnError maps provider refusals to the stable workflow-facing safety message.
func WorkflowTurnError(err error) error {
	if err == nil {
		return nil
	}
	if core.ClassifyErrorMessage(err.Error()).Subtype == "refusal" {
		return fmt.Errorf("Workflow stopped by a safety guardrail; no result is available.")
	}
	return fmt.Errorf("workflow worker turn failed: %w", err)
}

// ParseWorkflowSessionResult returns only the last assistant answer after validating its stop reason and output contract.
func ParseWorkflowSessionResult(log []byte, fields core.Fields) (any, error) {
	rows := bytes.Split(log, []byte("\n"))
	for i := len(rows) - 1; i >= 0; i-- {
		if len(bytes.TrimSpace(rows[i])) == 0 {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal(rows[i], &row); err != nil {
			return nil, fmt.Errorf("invalid row in workflow session log: %w", err)
		}
		switch row["type"] {
		case "message":
			message, _ := row["message"].(map[string]any)
			if message["role"] != "assistant" {
				return nil, fmt.Errorf("workflow has no final assistant message")
			}
			switch message["stopReason"] {
			case "stop":
				return core.ParseWorkflowOutput(fields, workflowMessageText(message))
			case "error":
				text, ok := message["errorMessage"].(string)
				if !ok || text == "" {
					text = "final model call failed"
				}
				return nil, WorkflowTurnError(fmt.Errorf("%s", text))
			default:
				return nil, fmt.Errorf("workflow did not finish with a final answer (stop reason: %v)", message["stopReason"])
			}
		case "custom_message", "customMessage":
			details, _ := row["details"].(map[string]any)
			if row["customType"] == core.PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE && details["success"] == false {
				return nil, WorkflowTurnError(fmt.Errorf("%s", workflowMessageText(row)))
			}
		}
	}
	return nil, fmt.Errorf("workflow has no final assistant message")
}

func workflowMessageText(message map[string]any) string {
	content, _ := message["content"].([]any)
	var text strings.Builder
	for _, item := range content {
		part, _ := item.(map[string]any)
		if part["type"] == "text" {
			if value, ok := part["text"].(string); ok {
				text.WriteString(value)
			}
		}
	}
	return text.String()
}
