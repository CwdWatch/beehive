package core

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

// KernelNotice is a durable custom row admitted as steering input.
type KernelNotice struct {
	Row          types.CustomMessage
	PreviewLabel string
}

// CreateAsyncBashCompletionMessage makes the durable notice for a finished detached command.
func CreateAsyncBashCompletionMessage(pid uint32, command string, exitCode int64, timestamp uint64) types.CustomMessage {
	encoded, _ := json.Marshal(command)
	content := fmt.Sprintf("[bash-done pid:%d exit:%d]\n\nCommand: %s", pid, exitCode, encoded)
	return types.CustomMessage{CustomType: ASYNC_BASH_COMPLETION_CUSTOM_TYPE, Content: types.UserContent{Text: content}, Display: true, Timestamp: timestamp, Rest: types.NewOrderedObject()}
}

// BashCompletionNotice wraps the durable row for steering admission.
func BashCompletionNotice(pid uint32, command string, exitCode int64) KernelNotice {
	row := CreateAsyncBashCompletionMessage(pid, command, exitCode, uint64(time.Now().UnixMilli()))
	return KernelNotice{Row: row, PreviewLabel: ASYNC_BASH_COMPLETION_PREVIEW_LABEL}
}

// BashConsumedNotice identifies a result consumed before notice delivery.
type BashConsumedNotice struct {
	PID     uint32
	Command string
}

// KernelNoticeSink admits one kernel notice.
type KernelNoticeSink func(KernelNotice)

// BashConsumedSink withdraws a notice that was already consumed.
type BashConsumedSink func(BashConsumedNotice)

// BashNoticeWake wakes an idle in-process runner.
type BashNoticeWake func()
