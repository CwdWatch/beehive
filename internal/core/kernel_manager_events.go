package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type ExecBuffers struct {
	stdout                    HeadTailBuffer
	stderr                    HeadTailBuffer
	result                    *string
	error                     *KernelError
	status                    ExecuteStatus
	diffs                     []KernelDiffDisplay
	attachments               []KernelAttachment
	attachmentOversized       bool
	sentAgentMessages         []KernelSentAgentMessage
	transcriptReads           []json.RawMessage
	bashCommands              *KernelBashCommands
	backgroundOutput          strings.Builder
	backgroundOutputTruncated bool
	backgroundOutputChars     int
	doneFields                json.RawMessage
	settled                   bool
	endedTurn                 bool
	timedOutAfterMS           *uint64
}
type executionOutcome struct {
	result InternalExecuteResult
	err    error
}
type activeExecution struct {
	buffersMu         sync.Mutex
	requestID         string
	writeFrame        func(json.RawMessage) error
	buffers           *ExecBuffers
	maxChars          int
	opts              ExecuteOptions
	started           time.Time
	done              chan struct{}
	resultTx          chan executionOutcome
	namespaceCode     bool
	restoresNamespace bool
}
type lateHandler struct {
	requestID string
	callback  LateSentAgentMessageCallback
}
type Guarded struct {
	lifecycle                        KernelLifecycle
	activeExecution                  *activeExecution
	backgroundBashHandles            map[string]int32
	bashActivityWaiters              map[string]chan json.RawMessage
	factoryActivityWaiters           map[string]chan json.RawMessage
	mcpStatusWaiters                 map[string]chan json.RawMessage
	pendingDoneWaiters               map[string]chan struct{}
	shutdownCleanup                  chan struct{}
	pendingBackgroundOutput          strings.Builder
	pendingBackgroundOutputTruncated bool
	pendingBackgroundOutputChars     int
	completedExecutions              uint64
	userExecutions                   uint64
	captureFreshness                 *CaptureFreshness
	freshnessEpoch                   uint64
	lateHandlers                     []lateHandler
	protocolRepair                   *RepairHandle
	pendingRebootstrap               bool
	captureSequence                  uint64
	restoredManifestStat             *ManifestStat
	restoredManifestStatSet          bool
	restoreBootHold                  *uint64
	pendingRestore                   bool
	restoreIncomplete                bool
	restoredNamespaceSkip            *RestoredNamespaceSkip
	flushingSnapshotForDispose       bool
}
type Inner struct {
	startMu                 sync.Mutex
	childMu                 sync.Mutex
	child                   *ChildHandle
	pythonMu                sync.Mutex
	resolvedPython          *string
	guardedMu               sync.Mutex
	guarded                 Guarded
	options                 KernelManagerOptions
	handledHostRequestIDs   map[string]struct{}
	handledHostRequestOrder []string
	hostRequests            sync.WaitGroup
	writeProtocolFrame      func(json.RawMessage) error
	idleMu                  sync.Mutex
	idleNotify              chan struct{}
	snapshotTimerMu         sync.Mutex
	snapshotTimer           *time.Timer
	freshnessStatClaim      atomic.Bool
	flushMu                 sync.Mutex
	flushMemo               *MemoSlot
	shutdownMemo            *MemoSlot
	repairMu                sync.Mutex
	rebootstrapMemo         *MemoSlot
	executionQueue          sync.Mutex
	diagnosticsMu           sync.Mutex
	diagnostics             strings.Builder
}
type ReplKernelManager struct{ inner *Inner }

func NewInner(options KernelManagerOptions) *Inner {
	return &Inner{guarded: Guarded{lifecycle: *NewKernelLifecycle(), backgroundBashHandles: map[string]int32{}, bashActivityWaiters: map[string]chan json.RawMessage{}, factoryActivityWaiters: map[string]chan json.RawMessage{}, mcpStatusWaiters: map[string]chan json.RawMessage{}, pendingDoneWaiters: map[string]chan struct{}{}}, options: options, handledHostRequestIDs: map[string]struct{}{}, idleNotify: make(chan struct{})}
}
func (m *ReplKernelManager) hasBackgroundWork() bool {
	if m == nil || m.inner == nil {
		return false
	}
	i := m.inner
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	return len(i.guarded.backgroundBashHandles) > 0
}
func (i *Inner) notifyBackgroundWorkSettled() {
	callback := i.options.OnBackgroundWorkSettled
	if callback == nil {
		return
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			i.appendDiagnostic(fmt.Sprintf("background work settled callback failed: %v", recovered))
		}
	}()
	callback()
}
func (i *Inner) appendKernelStderrText(text string) {
	i.diagnosticsMu.Lock()
	defer i.diagnosticsMu.Unlock()
	runes := []rune(i.diagnostics.String() + text)
	if len(runes) > MaxKernelStderrChars {
		runes = runes[len(runes)-MaxKernelStderrChars:]
	}
	i.diagnostics.Reset()
	i.diagnostics.WriteString(string(runes))
}
func (i *Inner) appendDiagnostic(message string) {
	line := "[kernel] " + message
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	i.appendKernelStderrText(line)
}
func (i *Inner) kernelStderr() string {
	i.diagnosticsMu.Lock()
	defer i.diagnosticsMu.Unlock()
	return i.diagnostics.String()
}
func (i *Inner) handleEvent(event Event, generation uint64) {
	switch event.Kind {
	case "display":
		obj := decodeJSONMap(event.Data)
		if activity, ok := obj[BashActivityDisplayMIME]; ok {
			i.handleBashActivity(activity)
			return
		}
		i.dispatchDisplay(event.ID, event.Data)
	case "ready":
		i.guardedMu.Lock()
		starting := i.guarded.lifecycle.startingMut()
		var ready chan ProtocolReadyResult
		if i.guarded.lifecycle.generation() == generation && starting != nil {
			ready = starting.readyTx
			starting.readyTx = nil
		}
		i.guardedMu.Unlock()
		if ready != nil {
			select {
			case ready <- ProtocolReadyResult{protocol: event.Protocol}:
			default:
			}
		}
	case "host_request":
		if event.ID != nil {
			i.startHostRequest(*event.ID, event.Data, generation, event.ToolCallID)
		}
	case "stdout":
		i.routeStream(event.ID, StreamStdout, event.Text)
	case "stderr":
		i.routeStream(event.ID, StreamStderr, event.Text)
	case "result":
		if event.ID != nil {
			i.guardedMu.Lock()
			execution := i.guarded.activeExecution
			i.guardedMu.Unlock()
			if execution != nil && execution.requestID == *event.ID {
				execution.buffersMu.Lock()
				execution.buffers.result = &event.Text
				execution.buffersMu.Unlock()
			}
		}
	case "error":
		i.handleProtocolError(event)
	case "done":
		if event.ID != nil {
			i.handleDone(*event.ID, event.Fields)
		}
	}
}
func decodeJSONMap(data json.RawMessage) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil {
		return nil
	}
	return obj
}
func (i *Inner) handleBashActivity(payload json.RawMessage) {
	obj := decodeJSONMap(payload)
	var id string
	var pid int64
	if json.Unmarshal(obj["id"], &id) != nil || json.Unmarshal(obj["pid"], &pid) != nil || pid <= 0 || len(id) != 32 {
		return
	}
	activeRaw := strings.TrimSpace(string(obj["active"]))
	if activeRaw != "true" && activeRaw != "false" {
		return
	}
	active := activeRaw == "true"
	for _, r := range id {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return
		}
	}
	settled := false
	i.guardedMu.Lock()
	if active {
		if _, ok := i.guarded.backgroundBashHandles[id]; !ok {
			i.guarded.backgroundBashHandles[id] = int32(pid)
		}
	} else if i.guarded.backgroundBashHandles[id] == int32(pid) {
		delete(i.guarded.backgroundBashHandles, id)
		settled = len(i.guarded.backgroundBashHandles) == 0
	}
	i.guardedMu.Unlock()
	if settled {
		i.notifyBackgroundWorkSettled()
	}
}
func (i *Inner) handleProtocolError(event Event) {
	i.guardedMu.Lock()
	execution := i.guarded.activeExecution
	i.guardedMu.Unlock()
	if event.ID != nil && execution != nil && execution.requestID == *event.ID {
		execution.buffersMu.Lock()
		execution.buffers.error = &KernelError{Ename: event.Ename, Evalue: event.Evalue, Traceback: event.Traceback}
		execution.buffers.status = ExecuteStatusError
		execution.buffersMu.Unlock()
		return
	}
	if event.ID == nil {
		i.appendDiagnostic("protocol error: " + event.Evalue)
	}
}
func (i *Inner) handleDone(id string, fields json.RawMessage) {
	i.guardedMu.Lock()
	resolve := func(m map[string]chan json.RawMessage) bool {
		ch := m[id]
		if ch == nil {
			return false
		}
		delete(m, id)
		i.guardedMu.Unlock()
		select {
		case ch <- append(json.RawMessage(nil), fields...):
		default:
		}
		return true
	}
	if resolve(i.guarded.bashActivityWaiters) || resolve(i.guarded.factoryActivityWaiters) || resolve(i.guarded.mcpStatusWaiters) {
		return
	}
	execution := i.guarded.activeExecution
	waiter := i.guarded.pendingDoneWaiters[id]
	if waiter != nil {
		delete(i.guarded.pendingDoneWaiters, id)
	}
	i.guardedMu.Unlock()
	obj := decodeJSONMap(fields)
	status := "error"
	_ = json.Unmarshal(obj["status"], &status)
	if execution != nil && execution.requestID == id {
		execution.buffersMu.Lock()
		if status != "ok" && execution.buffers.status == ExecuteStatusOK {
			execution.buffers.status = ExecuteStatusError
			if execution.buffers.error == nil {
				var reason string
				if json.Unmarshal(obj["reason"], &reason) == nil {
					execution.buffers.error = &KernelError{Ename: "KernelError", Evalue: reason, Traceback: []string{}}
				}
			}
		}
		execution.buffers.doneFields = append(json.RawMessage(nil), fields...)
		execution.buffersMu.Unlock()
		i.finishActiveExecution(execution)
		return
	}
	if waiter != nil {
		close(waiter)
	}
}

func (i *Inner) routeStream(id *string, stream StreamName, text string) {
	i.guardedMu.Lock()
	execution := i.guarded.activeExecution
	i.guardedMu.Unlock()
	if execution == nil || id == nil || execution.requestID != *id {
		i.appendBackgroundOutput(text)
		return
	}
	execution.buffersMu.Lock()
	switch stream {
	case StreamStdout:
		execution.buffers.stdout.Push(text, execution.maxChars)
	case StreamStderr:
		execution.buffers.stderr.Push(text, execution.maxChars)
	}
	execution.buffersMu.Unlock()
	if execution.opts.OnStream != nil {
		execution.opts.OnStream(text, stream)
	}
}
func (i *Inner) dispatchDisplay(id *string, data json.RawMessage) {
	execution := i.activeMatching(id)
	if execution == nil {
		i.dispatchLateSentAgentMessage(id, data)
		return
	}
	execution.buffersMu.Lock()
	settled := execution.buffers.settled
	execution.buffersMu.Unlock()
	if settled && i.dispatchLateSentAgentMessage(id, data) {
		return
	}
	obj := decodeJSONMap(data)
	execution.buffersMu.Lock()
	defer execution.buffersMu.Unlock()
	if payload, ok := obj[DiffDisplayMIME]; ok {
		if diff, ok := ParseDiffDisplay(payload); ok {
			execution.buffers.diffs = append(execution.buffers.diffs, *diff)
		}
	}
	if payload, ok := obj[AttachmentDisplayMIME]; ok {
		attachment, oversized := ParseAttachmentDisplay(payload)
		if oversized != nil {
			execution.buffers.attachmentOversized = true
			if !execution.buffers.stderr.IsEmpty() {
				execution.buffers.stderr.Push("\n", execution.maxChars)
			}
			execution.buffers.stderr.Push(fmt.Sprintf("attachment dropped: exceeds %d base64 chars", MaxAttachmentDataChars), execution.maxChars)
			execution.buffers.status = ExecuteStatusError
		} else if attachment != nil {
			execution.buffers.attachments = append(execution.buffers.attachments, *attachment)
		}
	}
	if payload, ok := obj[AgentMessageDisplayMIME]; ok {
		if message, ok := ParseSentAgentMessage(payload); ok {
			execution.buffers.sentAgentMessages = append(execution.buffers.sentAgentMessages, *message)
		}
	}
	if read, ok := obj[TranscriptReadDisplayMIME]; ok {
		execution.buffers.transcriptReads = append(execution.buffers.transcriptReads, append(json.RawMessage(nil), read...))
	}
	if payload, ok := obj[BashCommandDisplayMIME]; ok {
		commandObj := decodeJSONMap(payload)
		var command string
		var lines uint64
		if json.Unmarshal(commandObj["command"], &command) == nil && json.Unmarshal(commandObj["lines"], &lines) == nil {
			if execution.buffers.bashCommands == nil {
				execution.buffers.bashCommands = &KernelBashCommands{First: command, Count: 1, Lines: int(lines)}
			} else {
				execution.buffers.bashCommands.Count++
				execution.buffers.bashCommands.Lines += int(lines)
			}
		}
	}
}
func (i *Inner) activeMatching(id *string) *activeExecution {
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	e := i.guarded.activeExecution
	if e == nil || id == nil || e.requestID != *id {
		return nil
	}
	return e
}

func (i *Inner) appendBackgroundOutput(text string) {
	if text == "" {
		return
	}
	i.guardedMu.Lock()
	execution := i.guarded.activeExecution
	if execution == nil {
		if i.guarded.pendingBackgroundOutputChars >= MaxBackgroundOutputChars {
			i.guarded.pendingBackgroundOutputTruncated = true
			i.guardedMu.Unlock()
			return
		}
		AppendTruncated(&i.guarded.pendingBackgroundOutput, &i.guarded.pendingBackgroundOutputTruncated, &i.guarded.pendingBackgroundOutputChars, text, MaxBackgroundOutputChars)
		i.guardedMu.Unlock()
		return
	}
	i.guardedMu.Unlock()
	execution.buffersMu.Lock()
	if execution.buffers.backgroundOutputChars >= MaxBackgroundOutputChars {
		execution.buffers.backgroundOutputTruncated = true
		execution.buffersMu.Unlock()
		return
	}
	AppendTruncated(&execution.buffers.backgroundOutput, &execution.buffers.backgroundOutputTruncated, &execution.buffers.backgroundOutputChars, text, MaxBackgroundOutputChars)
	execution.buffersMu.Unlock()
}
func (m *ReplKernelManager) KernelStderr() string {
	if m == nil || m.inner == nil {
		return ""
	}
	return m.inner.kernelStderr()
}
