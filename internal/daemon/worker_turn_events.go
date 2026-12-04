package daemon

import (
	"bufio"
	"encoding/json"
	"os"
)

type RetryStartReason struct{ BackupModel *string }

func autoRetryStartEvent(attempt, maxAttempts uint32, delayMS uint64, errorMessage string, reason RetryStartReason) json.RawMessage {
	type retryStart struct {
		Type         string  `json:"type"`
		Attempt      uint32  `json:"attempt"`
		MaxAttempts  uint32  `json:"maxAttempts"`
		DelayMS      uint64  `json:"delayMs"`
		ErrorMessage string  `json:"errorMessage"`
		Reason       string  `json:"reason,omitempty"`
		BackupModel  *string `json:"backupModel,omitempty"`
	}
	event := retryStart{Type: "auto_retry_start", Attempt: attempt, MaxAttempts: maxAttempts, DelayMS: delayMS, ErrorMessage: errorMessage}
	if reason.BackupModel != nil {
		event.Reason = "backup"
		event.BackupModel = reason.BackupModel
	}
	raw, _ := json.Marshal(event)
	return raw
}
func autoRetryEndEvent(aborted, success bool, attempt uint32, finalError, restoredModel *string) json.RawMessage {
	type retryEnd struct {
		Type          string  `json:"type"`
		Success       bool    `json:"success"`
		Attempt       uint32  `json:"attempt"`
		Aborted       *bool   `json:"aborted,omitempty"`
		FinalError    *string `json:"finalError,omitempty"`
		RestoredModel *string `json:"restoredModel,omitempty"`
	}
	event := retryEnd{Type: "auto_retry_end", Success: success, Attempt: attempt, FinalError: finalError, RestoredModel: restoredModel}
	if aborted {
		value := true
		event.Aborted = &value
	}
	raw, _ := json.Marshal(event)
	return raw
}

// appendEventLog writes diagnostic frames to the configured verification log.
func appendEventLog(frames []json.RawMessage) {
	path := os.Getenv("PA_DAEMON_EVENT_LOG")
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer file.Close()
	writer := bufio.NewWriter(file)
	for _, frame := range frames {
		_, _ = writer.Write(frame)
		_ = writer.WriteByte('\n')
	}
	_ = writer.Flush()
}

// isAbortedWireRow detects an aborted assistant message in an event payload.
func isAbortedWireRow(event json.RawMessage) bool {
	var value map[string]json.RawMessage
	if json.Unmarshal(event, &value) != nil {
		return false
	}
	var stop string
	_ = json.Unmarshal(value["stopReason"], &stop)
	return stop == "aborted"
}

// engineEventProjection is the wire-independent subset needed for abort gating and frame shaping.
type engineEventProjection struct {
	Kind     string
	Message  json.RawMessage
	Messages []json.RawMessage
	Aborted  bool
	Fields   map[string]json.RawMessage
}

func isAbortedProjectedRow(event engineEventProjection) bool {
	switch event.Kind {
	case "assistant_message", "assistant_update", "turn_end":
		return isAbortedWireRow(event.Message)
	case "agent_end":
		for _, message := range event.Messages {
			if isAbortedWireRow(message) {
				return true
			}
		}
		return false
	case "auto_retry_end":
		return event.Aborted
	default:
		return false
	}
}

func isAbortSettleProjection(event engineEventProjection) bool {
	switch event.Kind {
	case "model_change", "tool_execution_end", "tool_result_message", "turn_end", "agent_end", "done", "done_aborted":
		return true
	default:
		return false
	}
}

// eventFrames projects engine event rows to their client-visible frame sequence.
func eventFrames(event engineEventProjection) []json.RawMessage {
	frame := func(kind string, fields map[string]json.RawMessage) json.RawMessage {
		value := make(map[string]json.RawMessage, len(fields)+1)
		for key, raw := range fields {
			value[key] = raw
		}
		typeRaw, _ := json.Marshal(kind)
		value["type"] = typeRaw
		encoded, _ := json.Marshal(value)
		return encoded
	}
	messageFields := map[string]json.RawMessage{"message": event.Message}
	switch event.Kind {
	case "user_message", "tool_result_message", "custom_message":
		return []json.RawMessage{frame("message_start", messageFields), frame("message_end", messageFields)}
	case "assistant_message":
		return []json.RawMessage{frame("message_end", messageFields)}
	case "agent_start", "turn_start":
		return []json.RawMessage{frame(event.Kind, nil)}
	case "agent_end":
		fields := map[string]json.RawMessage{}
		if event.Messages != nil {
			fields["messages"], _ = json.Marshal(event.Messages)
		}
		if event.Aborted {
			fields["aborted"] = json.RawMessage("true")
		}
		return []json.RawMessage{frame("agent_end", fields)}
	case "turn_end":
		return []json.RawMessage{frame("turn_end", event.Fields)}
	default:
		return nil
	}
}
