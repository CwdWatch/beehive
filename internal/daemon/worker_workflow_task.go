package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type WorkflowDescription struct {
	Text    string
	Details json.RawMessage
	Summary *string
}

// describeWorkflowResult renders the durable custom-row text and details for a workflow result.
func describeWorkflowResult(name string, output json.RawMessage, runErr error, contextField string, memoryBackup string) WorkflowDescription {
	details := map[string]any{"workflow": name}
	text := ""
	var summary *string
	if runErr != nil {
		text = fmt.Sprintf("Workflow %s failed: %v", name, runErr)
		details["severity"] = "error"
		details["error"] = runErr.Error()
	} else {
		var value any
		_ = json.Unmarshal(output, &value)
		var pretty bytes.Buffer
		if json.Indent(&pretty, output, "", "  ") == nil {
			output = pretty.Bytes()
		}
		formatted := strings.TrimSpace(string(output))
		text = fmt.Sprintf("Workflow %s\n%s", name, formatted)
		details["severity"] = "info"
		details["output"] = value
		if contextField != "" {
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(output, &fields)
			if raw := fields[contextField]; len(raw) > 0 {
				var candidate string
				if json.Unmarshal(raw, &candidate) == nil && strings.TrimSpace(candidate) != "" {
					summary = &candidate
				}
			}
		}
		if contextField != "" && summary == nil {
			text += "\nContext rewrite failed: the configured output field was empty."
			details["severity"] = "error"
			details["contextApplied"] = false
		}
	}
	if memoryBackup != "" {
		details["memoryApplied"] = true
		details["memoryBackup"] = memoryBackup
	}
	raw, _ := json.Marshal(details)
	return WorkflowDescription{Text: text, Details: raw, Summary: summary}
}

// workflowContinuation builds the human-priority follow-up after a successful interrupting workflow.
func workflowContinuation(runID string, busy bool) QueuedItem {
	policy := TurnDirect
	if busy {
		policy = TurnQueued
	}
	key := "workflow-continuation:" + runID
	return QueuedItem{Message: "Continue from the updated self.session state. Resume the interrupted task without repeating completed work.", Priority: PriorityHuman, QueueKey: &key, QueueVisible: busy, Policy: policy}
}
