package daemon

import (
	"bufio"
	"encoding/json"
	"os"
)

type RetryStartReason struct{ BackupModel *string }

func autoRetryStartEvent(attempt, maxAttempts uint32, delayMS uint64, errorMessage string, reason RetryStartReason) json.RawMessage {
	event := map[string]any{"type": "auto_retry_start", "attempt": attempt, "maxAttempts": maxAttempts, "delayMs": delayMS, "errorMessage": errorMessage}
	if reason.BackupModel != nil {
		event["reason"] = "backup"
		event["backupModel"] = *reason.BackupModel
	}
	raw, _ := json.Marshal(event)
	return raw
}
func autoRetryEndEvent(aborted, success bool, attempt uint32, finalError, restoredModel *string) json.RawMessage {
	event := map[string]any{"type": "auto_retry_end", "success": success, "attempt": attempt}
	if aborted {
		event["aborted"] = true
	}
	if finalError != nil {
		event["finalError"] = *finalError
	}
	if restoredModel != nil {
		event["restoredModel"] = *restoredModel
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
