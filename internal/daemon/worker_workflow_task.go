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

// workflowMemoryRewrite applies the configured output field. An apply failure
// replaces an otherwise successful workflow result with an error, matching the
// task's fail-closed memory semantics.
func workflowMemoryRewrite(output json.RawMessage, field string, apply func(json.RawMessage) (string, error)) (string, error) {
	if field == "" {
		return "", nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(output, &fields); err != nil {
		return "", fmt.Errorf("workflow memory output must be an object: %w", err)
	}
	value, ok := fields[field]
	if !ok {
		return "", fmt.Errorf("workflow memory output field %q is missing", field)
	}
	backup, err := apply(value)
	if err != nil {
		return "", fmt.Errorf("apply workflow memory rewrite: %w", err)
	}
	return backup, nil
}

// enqueueWorkflowContinuation inserts the continuation into the correct lane.
// Priority insertion preserves FIFO order among equal-priority work.
func enqueueWorkflowContinuation(core *SessionCore, runID string) {
	item := workflowContinuation(runID, core.Busy)
	if core.Busy {
		core.FollowUp = EnqueuePriority(core.FollowUp, item)
	} else {
		core.Steering = EnqueuePriority(core.Steering, item)
	}
}

// workflowResultCustomRow creates the persisted slash-command result row.
func workflowResultCustomRow(name string, description WorkflowDescription, timestamp uint64, customType string) json.RawMessage {
	row := struct {
		Role       string          `json:"role"`
		CustomType string          `json:"customType"`
		Content    string          `json:"content"`
		Display    bool            `json:"display"`
		Timestamp  uint64          `json:"timestamp"`
		Details    json.RawMessage `json:"details"`
	}{"custom", customType, description.Text, true, timestamp, description.Details}
	encoded, _ := json.Marshal(row)
	return encoded
}
