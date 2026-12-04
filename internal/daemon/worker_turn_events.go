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
