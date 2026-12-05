package daemon

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
)

// ProviderBlockActions captures plugin suppression and recovery instructions.
type ProviderBlockActions struct {
	HideReply  bool    `json:"hide_reply"`
	Prompt     *string `json:"prompt,omitempty"`
	HidePrompt bool    `json:"hide_prompt"`
	ReportTo   *string `json:"report_to,omitempty"`
}

// ProviderBlockDiagnostic extracts refusal/safety kind from stream diagnostics.
func ProviderBlockDiagnostic(stopReason string, hasError bool, diagnostics []map[string]any) string {
	if stopReason != "stop" || hasError {
		return ""
	}
	for _, d := range diagnostics {
		if d["kind"] != "provider_stream_failure" {
			continue
		}
		details, _ := d["details"].(map[string]any)
		kind, _ := details["kind"].(string)
		if kind == "refusal" || kind == "safety" {
			return kind
		}
	}
	return ""
}

// ClaimProviderBlockRecovery claims at most one plugin recovery per run.
func ClaimProviderBlockRecovery(kind string, claimed *atomic.Bool) bool {
	return (kind == "refusal" || kind == "safety") && claimed.CompareAndSwap(false, true)
}

// RetryRunner retries an operation with bounded exponential delay and cancellation.
type RetryRunner struct {
	MaxAttempts  uint32
	InitialDelay time.Duration
	MaxDelay     time.Duration
}

// Run invokes attempt starting at one and returns the final value/error.
func (r RetryRunner) Run(ctx context.Context, attempt func(uint32) error, retryable func(error) bool) error {
	max := r.MaxAttempts
	if max == 0 {
		max = 1
	}
	delay := r.InitialDelay
	for n := uint32(1); ; n++ {
		err := attempt(n)
		if err == nil || n >= max || retryable == nil || !retryable(err) {
			return err
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		if r.MaxDelay > 0 && delay > r.MaxDelay/2 {
			delay = r.MaxDelay
		} else {
			delay *= 2
		}
	}
}

// SessionWireValue serializes one loop message using the daemon's persisted wire shape.
func sessionWireValue(message agent.AgentMessage) (map[string]any, error) {
	var encoded []byte
	var err error
	switch {
	case message.Assistant != nil:
		encoded, err = json.Marshal(message.Assistant)
	case message.User != nil:
		encoded, err = json.Marshal(message.User)
	case message.ToolResult != nil:
		encoded, err = json.Marshal(message.ToolResult)
	default:
		encoded, err = json.Marshal(map[string]any{"content": message.Content, "timestamp": message.Timestamp})
	}
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if err := json.Unmarshal(encoded, &value); err != nil {
		return nil, err
	}
	value["role"] = message.RoleName()
	return value, nil
}

// AgentEventValue converts one loop event to its daemon event envelope.
func agentEventValue(event agent.AgentEvent) (EngineEvent, bool, error) {
	payload := map[string]any{}
	var kind string
	switch event.Kind {
	case "agentStart":
		kind = "agent_start"
	case "agentEnd":
		kind = "agent_end"
		messages := make([]map[string]any, 0, len(event.Messages))
		for _, message := range event.Messages {
			value, err := sessionWireValue(message)
			if err != nil {
				return EngineEvent{}, false, err
			}
			messages = append(messages, value)
		}
		payload["messages"] = messages
		if event.Aborted {
			payload["aborted"] = true
		}
	case "turnStart":
		kind = "turn_start"
	case "turnEnd":
		kind = "turn_end"
	case "messageStart", "messageEnd":
		kind = "message_start"
		if event.Kind == "messageEnd" {
			kind = "message_end"
		}
		if event.Message != nil {
			value, err := sessionWireValue(*event.Message)
			if err != nil {
				return EngineEvent{}, false, err
			}
			payload["message"] = value
		}
	case "toolExecutionStart", "toolExecutionUpdate", "toolExecutionProgress", "toolExecutionEnd":
		switch event.Kind {
		case "toolExecutionStart":
			kind = "tool_execution_start"
		case "toolExecutionUpdate":
			kind = "tool_execution_update"
		case "toolExecutionProgress":
			kind = "tool_execution_progress"
		case "toolExecutionEnd":
			kind = "tool_execution_end"
		}
		payload["toolCallId"] = event.ToolCallID
		payload["toolName"] = event.ToolName
		if event.Args != nil {
			payload["args"] = event.Args
		}
		if event.Result != nil {
			payload["result"] = event.Result
		}
		if event.PartialResult != nil {
			payload["partialResult"] = event.PartialResult
		}
		if event.IsError {
			payload["isError"] = true
		}
		if event.ElapsedMS != 0 {
			payload["elapsedMs"] = event.ElapsedMS
		}
	default:
		return EngineEvent{}, false, nil
	}
	value, err := EngineEventValue(kind, payload)
	return value, true, err
}
