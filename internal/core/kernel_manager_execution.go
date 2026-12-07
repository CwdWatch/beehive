package core

import (
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"
)

func writeCapturedFrame(writeFrame func(json.RawMessage) error, frame json.RawMessage) error {
	if writeFrame == nil {
		return fmt.Errorf("Kernel stdin is not connected")
	}
	return writeFrame(frame)
}
func (execution *activeExecution) interrupt(requestID *string) error {
	frame := map[string]any{"type": "interrupt"}
	if requestID != nil {
		frame["id"] = *requestID
	}
	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if execution.writeFrame == nil {
		return fmt.Errorf("Kernel stdin is not connected")
	}
	return execution.writeFrame(data)
}
func (i *Inner) forceAbort(execution *activeExecution) {
	i.guardedMu.Lock()
	active := i.guarded.activeExecution == execution
	i.guardedMu.Unlock()
	if !active {
		return
	}
	execution.buffersMu.Lock()
	execution.buffers.status = ExecuteStatusAborted
	execution.buffersMu.Unlock()
	i.resolveExecution(execution, false)
}
func (i *Inner) waitForActiveExecutionToClearForReuse(signal *AbortSignal) error {
	started := time.Now()
	for {
		i.idleMu.Lock()
		notified := i.idleNotify
		i.idleMu.Unlock()
		i.guardedMu.Lock()
		if i.guarded.activeExecution == nil {
			i.guardedMu.Unlock()
			return nil
		}
		if i.guarded.lifecycle.isShutDown() {
			i.guardedMu.Unlock()
			return fmt.Errorf("Kernel has been shut down")
		}
		active := i.guarded.activeExecution
		i.guardedMu.Unlock()
		elapsed := time.Since(started)
		if elapsed >= time.Duration(KernelBusyReuseWaitMS)*time.Millisecond {
			break
		}
		wait := time.Duration(KernelBusyReuseWaitMS)*time.Millisecond - elapsed
		interval := time.Duration(KernelBusyInterruptIntervalMS) * time.Millisecond
		if wait > interval {
			wait = interval
		}
		go func() { _ = active.interrupt(&active.requestID) }()
		timer := time.NewTimer(wait)
		select {
		case <-notified:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		case <-func() <-chan struct{} {
			if signal == nil {
				return nil
			}
			return signal.Cancelled()
		}():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return nil
		}
	}
	i.guardedMu.Lock()
	busy := i.guarded.activeExecution != nil
	i.guardedMu.Unlock()
	if busy {
		return fmt.Errorf("%s", KernelBusyAfterInterruptMessage)
	}
	return nil
}
func (i *Inner) notifyActiveExecutionIdle() {
	i.idleMu.Lock()
	close(i.idleNotify)
	i.idleNotify = make(chan struct{})
	i.idleMu.Unlock()
}
func (i *Inner) rejectActiveExecution(message string) {
	i.guardedMu.Lock()
	execution := i.guarded.activeExecution
	i.guarded.activeExecution = nil
	i.guardedMu.Unlock()
	i.rejectDetachedExecution(execution, message)
}
func (i *Inner) rejectDetachedExecution(execution *activeExecution, message string) {
	if execution == nil {
		return
	}
	execution.buffersMu.Lock()
	if execution.buffers.settled {
		execution.buffersMu.Unlock()
		i.notifyActiveExecutionIdle()
		return
	}
	execution.buffers.settled = true
	execution.buffersMu.Unlock()
	if execution.resultTx != nil {
		select {
		case execution.resultTx <- executionOutcome{err: fmt.Errorf("%s", message)}:
		default:
		}
	}
	if execution.done != nil {
		select {
		case <-execution.done:
		default:
			close(execution.done)
		}
	}
	i.notifyActiveExecutionIdle()
}
func (i *Inner) finishActiveExecution(execution *activeExecution) {
	i.guardedMu.Lock()
	active := i.guarded.activeExecution == execution
	i.guardedMu.Unlock()
	if !active {
		return
	}
	i.resolveExecution(execution, true)
}
func (i *Inner) resolveExecution(execution *activeExecution, clearActive bool) {
	didClear := false
	if clearActive {
		i.guardedMu.Lock()
		if i.guarded.activeExecution == execution {
			i.guarded.activeExecution = nil
			didClear = true
		}
		i.guardedMu.Unlock()
	}
	execution.buffersMu.Lock()
	buffers := execution.buffers
	if !buffers.settled {
		buffers.settled = true
		i.guardedMu.Lock()
		i.guarded.completedExecutions++
		if !execution.opts.Internal {
			i.guarded.userExecutions++
		}
		if execution.namespaceCode || execution.restoresNamespace {
			i.guarded.captureFreshness = nil
			i.guarded.freshnessEpoch++
		}
		i.guardedMu.Unlock()
		if execution.opts.OnLateSentAgentMessage != nil {
			i.registerLateSentAgentMessageHandler(execution.requestID, execution.opts.OnLateSentAgentMessage)
		}
		stdout := buffers.stdout.Finish(execution.maxChars)
		stderr := buffers.stderr.Finish(execution.maxChars)
		resultText := buffers.result
		if resultText != nil && utf8.RuneCountInString(*resultText) > execution.maxChars {
			end := runeByteOffset(*resultText, execution.maxChars)
			clipped := (*resultText)[:end] + fmt.Sprintf("\n[... output truncated at %d chars ...]", execution.maxChars)
			resultText = &clipped
		}
		status := buffers.status
		userAborted := execution.opts.Signal != nil && execution.opts.Signal.IsAborted()
		if userAborted {
			status = ExecuteStatusAborted
		}
		timedOut := buffers.timedOutAfterMS
		if userAborted || status == ExecuteStatusOK {
			timedOut = nil
		}
		background := buffers.backgroundOutput.String()
		if buffers.backgroundOutputTruncated {
			background += fmt.Sprintf("\n[... background output truncated at %d chars ...]", MaxBackgroundOutputChars)
		}
		buffers.backgroundOutput.Reset()
		buffers.backgroundOutputChars = 0
		var release json.RawMessage
		var contextNote *string
		doneFields := append(json.RawMessage(nil), buffers.doneFields...)
		if status == ExecuteStatusOK && len(doneFields) > 0 {
			fields := decodeJSONMap(doneFields)
			if raw, ok := fields["releaseToolOutputs"]; ok {
				release = append(json.RawMessage(nil), raw...)
				delete(fields, "releaseToolOutputs")
			}
			if raw, ok := fields["contextNote"]; ok {
				var note string
				if json.Unmarshal(raw, &note) == nil && utf8.RuneCountInString(note) <= 2000 {
					contextNote = &note
				}
				delete(fields, "contextNote")
			}
			doneFields, _ = json.Marshal(fields)
		}
		execResult := ExecuteResult{Status: status, Stdout: stdout, Stderr: stderr, Result: resultText, Diffs: nonEmptyDiffs(buffers.diffs), Attachments: nonEmptyAttachments(buffers.attachments), SentAgentMessages: nonEmptyAgentMessages(buffers.sentAgentMessages), BashCommands: buffers.bashCommands, TranscriptReads: nonEmptyRawMessages(buffers.transcriptReads), ReleaseToolOutputs: release, ContextNote: contextNote, BackgroundOutput: nonEmptyString(background), EndedTurn: buffers.endedTurn, Error: buffers.error, DurationMS: uint64Ptr(uint64(time.Since(execution.started).Milliseconds())), TimedOutAfterMS: timedOut}
		buffers.diffs = nil
		buffers.attachments = nil
		buffers.sentAgentMessages = nil
		buffers.transcriptReads = nil
		buffers.bashCommands = nil
		buffers.result = nil
		buffers.error = nil
		buffers.doneFields = nil
		execution.buffersMu.Unlock()
		if execution.resultTx != nil {
			out := InternalExecuteResult{result: execResult, doneFields: doneFields}
			select {
			case execution.resultTx <- executionOutcome{result: out}:
			default:
			}
		}
		if execution.done != nil {
			select {
			case <-execution.done:
			default:
				close(execution.done)
			}
		}
	} else {
		execution.buffersMu.Unlock()
	}
	if didClear {
		i.notifyActiveExecutionIdle()
	}
}
func nonEmptyDiffs(v []KernelDiffDisplay) []KernelDiffDisplay {
	if len(v) == 0 {
		return nil
	}
	return v
}
func nonEmptyAttachments(v []KernelAttachment) []KernelAttachment {
	if len(v) == 0 {
		return nil
	}
	return v
}
func nonEmptyAgentMessages(v []KernelSentAgentMessage) []KernelSentAgentMessage {
	if len(v) == 0 {
		return nil
	}
	return v
}
func nonEmptyRawMessages(v []json.RawMessage) []json.RawMessage {
	if len(v) == 0 {
		return nil
	}
	return v
}
func nonEmptyString(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}
func uint64Ptr(v uint64) *uint64 { return &v }
func (i *Inner) registerLateSentAgentMessageHandler(requestID string, callback LateSentAgentMessageCallback) {
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	out := i.guarded.lateHandlers[:0]
	for _, entry := range i.guarded.lateHandlers {
		if entry.requestID != requestID {
			out = append(out, entry)
		}
	}
	i.guarded.lateHandlers = append(out, lateHandler{requestID, callback})
	for len(i.guarded.lateHandlers) > MaxLateSentAgentMessageHandlers {
		i.guarded.lateHandlers = i.guarded.lateHandlers[1:]
	}
}
func (i *Inner) dispatchLateSentAgentMessage(requestID *string, data json.RawMessage) bool {
	if requestID == nil {
		return false
	}
	obj := decodeJSONMap(data)
	payload, ok := obj[AgentMessageDisplayMIME]
	if !ok {
		return false
	}
	message, ok := parseSentAgentMessage(payload)
	if !ok {
		return false
	}
	i.guardedMu.Lock()
	index := -1
	for j, h := range i.guarded.lateHandlers {
		if h.requestID == *requestID {
			index = j
			break
		}
	}
	if index < 0 {
		i.guardedMu.Unlock()
		return false
	}
	entry := i.guarded.lateHandlers[index]
	i.guarded.lateHandlers = append(i.guarded.lateHandlers[:index], i.guarded.lateHandlers[index+1:]...)
	i.guarded.lateHandlers = append(i.guarded.lateHandlers, entry)
	i.guardedMu.Unlock()
	entry.callback(*message)
	return true
}
