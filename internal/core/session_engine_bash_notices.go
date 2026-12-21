package core

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"weak"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// KernelNotice is a durable custom row admitted as steering input.
type KernelNotice struct {
	Row          CustomMessage
	PreviewLabel string
}

// CreateAsyncBashCompletionMessage makes the visible output and structured identity for a background completion.
func CreateAsyncBashCompletionMessage(pid uint32, command string, exitCode int64, timestamp uint64) CustomMessage {
	encodedCommand, _ := json.Marshal(command)
	// encoding/json escapes HTML and line separators, unlike serde_json.
	var quoted strings.Builder
	for i := 0; i < len(encodedCommand); i++ {
		if encodedCommand[i] == '\\' && i+1 < len(encodedCommand) {
			if encodedCommand[i+1] == '\\' {
				quoted.Write(encodedCommand[i : i+2])
				i++
				continue
			}
			if i+6 <= len(encodedCommand) {
				switch string(encodedCommand[i : i+6]) {
				case `\u003c`, `\u003e`, `\u0026`, `\u2028`, `\u2029`:
					value, _ := strconv.ParseUint(string(encodedCommand[i+2:i+6]), 16, 16)
					quoted.WriteRune(rune(value))
					i += 5
					continue
				}
			}
		}
		quoted.WriteByte(encodedCommand[i])
	}
	content := fmt.Sprintf("[bash-done pid:%d exit:%d]\n\nCommand: %s", pid, exitCode, quoted.String())
	details, _ := json.Marshal(struct {
		PID      uint32 `json:"pid"`
		Command  string `json:"command"`
		ExitCode int64  `json:"exitCode"`
	}{PID: pid, Command: command, ExitCode: exitCode})
	return CustomMessage{CustomType: ASYNC_BASH_COMPLETION_CUSTOM_TYPE, Content: types.UserContent{Text: content}, Display: true, Details: details, Timestamp: timestamp, Rest: types.NewOrderedObject()}
}

// BashCompletionNotice builds the durable row for one finished detached command.
func BashCompletionNotice(pid uint32, command string, exitCode int64) KernelNotice {
	row := CreateAsyncBashCompletionMessage(pid, command, exitCode, NowMillis())
	return KernelNotice{Row: row, PreviewLabel: ASYNC_BASH_COMPLETION_PREVIEW_LABEL}
}

// KernelNoticeSink admits a validated custom row.
type KernelNoticeSink func(KernelNotice) error

// BashConsumedNotice identifies a result read before its completion notice was delivered.
type BashConsumedNotice struct {
	PID     uint32
	Command string
}

// BashConsumedSink withdraws one stale queued completion row.
type BashConsumedSink func(BashConsumedNotice) error

// BashNoticeWake resumes an idle daemonless embedding after steering admission.
type BashNoticeWake func()

// RegisterKernelNoticeHostHandlers registers detached-command, consumed-result, and factory progress requests.
func RegisterKernelNoticeHostHandlers(notice KernelNoticeSink, consumed BashConsumedSink, handlers *HostRequestHandlers) {
	handlers.Register(BASH_COMPLETED_REQUEST_TYPE, func(payload HostRequestPayload) (json.RawMessage, error) {
		n, err := validateBashCompletion(payload.Data)
		if err != nil {
			return nil, err
		}
		if err := notice(n); err != nil {
			return nil, err
		}
		return json.RawMessage(`{}`), nil
	})
	handlers.Register("bash.consumed", func(payload HostRequestPayload) (json.RawMessage, error) {
		n, err := validateBashConsumed(payload.Data)
		if err != nil {
			return nil, err
		}
		if err := consumed(n); err != nil {
			return nil, err
		}
		return json.RawMessage(`{}`), nil
	})
	handlers.Register("factory.progress", func(payload HostRequestPayload) (json.RawMessage, error) {
		n, err := validateFactoryProgress(payload.Data)
		if err != nil {
			return nil, err
		}
		if err := notice(n); err != nil {
			return nil, err
		}
		return json.RawMessage(`{}`), nil
	})
}

func validateBashConsumed(data json.RawMessage) (BashConsumedNotice, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return BashConsumedNotice{}, err
	}
	var pid uint64
	if len(raw["pid"]) == 0 || json.Unmarshal(raw["pid"], &pid) != nil || pid == 0 || pid > uint64(^uint32(0)) {
		return BashConsumedNotice{}, fmt.Errorf("bash.completed pid must be a positive integer")
	}
	var command string
	if len(raw["command"]) == 0 || json.Unmarshal(raw["command"], &command) != nil || command == "" {
		return BashConsumedNotice{}, fmt.Errorf("bash.completed command must be a non-empty string")
	}
	return BashConsumedNotice{PID: uint32(pid), Command: command}, nil
}
func validateBashCompletion(data json.RawMessage) (KernelNotice, error) {
	consumed, err := validateBashConsumed(data)
	if err != nil {
		return KernelNotice{}, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return KernelNotice{}, err
	}
	var exitCode int64
	if len(raw["exitCode"]) == 0 || string(raw["exitCode"]) == "null" || json.Unmarshal(raw["exitCode"], &exitCode) != nil {
		return KernelNotice{}, fmt.Errorf("bash.completed exitCode must be an integer")
	}
	notice := BashCompletionNotice(consumed.PID, consumed.Command, exitCode)
	// The kernel reports finished Python tasks on the same request; the command is the task's name.
	if string(raw["task"]) == "true" {
		status := "finished"
		if exitCode != 0 {
			status = "failed"
		}
		notice.Row.Content.Text = fmt.Sprintf("[task-done %s]\n\nPython task: %s", status, consumed.Command)
		notice.Row.Details, _ = json.Marshal(map[string]any{"pid": consumed.PID, "command": consumed.Command, "task": true})
		notice.PreviewLabel = "Python task"
	}
	return notice, nil
}
func validateFactoryProgress(data json.RawMessage) (KernelNotice, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return KernelNotice{}, err
	}
	required := func(key string, value json.RawMessage) (string, error) {
		var text string
		if len(value) == 0 || json.Unmarshal(value, &text) != nil || text == "" {
			return "", fmt.Errorf("factory.progress %s must be a non-empty string", key)
		}
		return text, nil
	}
	runID, err := required("run_id", raw["run_id"])
	if err != nil {
		return KernelNotice{}, err
	}
	kind, err := required("kind", raw["kind"])
	if err != nil {
		return KernelNotice{}, err
	}
	detail, err := required("detail", raw["detail"])
	if err != nil {
		return KernelNotice{}, err
	}
	var node *string
	if len(raw["node"]) > 0 {
		value, err := required("node", raw["node"])
		if err != nil {
			return KernelNotice{}, err
		}
		node = &value
	}
	return KernelNotice{Row: CreateFactoryProgressMessage(runID, kind, node, detail, NowMillis()), PreviewLabel: FACTORY_PROGRESS_PREVIEW_LABEL}, nil
}

// BashNoticeAgentSlot is a late-bound weak reference so registered handlers do not retain a session agent.
type BashNoticeAgentSlot struct {
	mu  sync.Mutex
	ref weak.Pointer[agent.Agent]
}

func (slot *BashNoticeAgentSlot) Bind(a *agent.Agent) {
	slot.mu.Lock()
	slot.ref = weak.Make(a)
	slot.mu.Unlock()
}
func boundBashNoticeAgent(slot *BashNoticeAgentSlot) *agent.Agent {
	if slot == nil {
		return nil
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	return slot.ref.Value()
}

// RegisterInProcessKernelNoticeHandlers wires validated kernel notices to the live agent's steering queue.
func RegisterInProcessKernelNoticeHandlers(wake BashNoticeWake, slot *BashNoticeAgentSlot, handlers *HostRequestHandlers) {
	notice := func(n KernelNotice) error {
		a := boundBashNoticeAgent(slot)
		if a == nil {
			return nil
		}
		row, ok := SessionMessageToLoop(SessionAgentMessage{Custom: n.Row})
		if !ok {
			return nil
		}
		a.Steer(agent.SingleAgentMessage(row))
		if wake != nil {
			wake()
		}
		return nil
	}
	consumed := func(n BashConsumedNotice) error {
		a := boundBashNoticeAgent(slot)
		if a == nil {
			return nil
		}
		withdrawn := false
		a.RemoveQueuedMessages(func(row agent.AgentMessage) bool {
			if withdrawn || !isQueuedCompletionRow(row, n) {
				return false
			}
			withdrawn = true
			return true
		})
		return nil
	}
	RegisterKernelNoticeHostHandlers(notice, consumed, handlers)
}

func isQueuedCompletionRow(row agent.AgentMessage, notice BashConsumedNotice) bool {
	if row.RoleName() != "custom" || row.Payload == nil || row.Payload["customType"] != ASYNC_BASH_COMPLETION_CUSTOM_TYPE {
		return false
	}
	details, ok := row.Payload["details"].(map[string]any)
	if !ok {
		return false
	}
	var pid uint64
	switch value := details["pid"].(type) {
	case float64:
		if value < 0 || value != float64(uint64(value)) {
			return false
		}
		pid = uint64(value)
	case json.Number:
		parsed, err := strconv.ParseUint(string(value), 10, 32)
		if err != nil {
			return false
		}
		pid = parsed
	case uint64:
		pid = value
	default:
		return false
	}
	command, ok := details["command"].(string)
	return ok && pid == uint64(notice.PID) && command == notice.Command
}
