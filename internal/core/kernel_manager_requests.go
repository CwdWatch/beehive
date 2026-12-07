package core

import (
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func AppendTruncated(buffer *strings.Builder, truncated *bool, chars *int, text string, maxChars int) {
	if *chars >= maxChars {
		if text != "" {
			*truncated = true
		}
		return
	}
	remaining := maxChars - *chars
	n := utf8.RuneCountInString(text)
	if n <= remaining {
		buffer.WriteString(text)
		*chars += n
		return
	}
	end := runeByteOffset(text, remaining)
	buffer.WriteString(text[:end])
	*chars = maxChars
	*truncated = true
}
func runeByteOffset(text string, n int) int {
	if n <= 0 {
		return 0
	}
	i := 0
	for pos := range text {
		if i == n {
			return pos
		}
		i++
	}
	return len(text)
}

type HeadTailBuffer struct {
	head, tail                    strings.Builder
	headChars, tailChars, omitted int
}

func (b *HeadTailBuffer) IsEmpty() bool   { return b.head.Len() == 0 && b.tail.Len() == 0 }
func splitHeadTailCap(max int) (int, int) { tail := max / 4; return max - tail, tail }
func (b *HeadTailBuffer) Push(text string, max int) {
	headCap, tailCap := splitHeadTailCap(max)
	if b.headChars < headCap {
		remaining := headCap - b.headChars
		n := utf8.RuneCountInString(text)
		if n <= remaining {
			b.head.WriteString(text)
			b.headChars += n
			return
		}
		end := runeByteOffset(text, remaining)
		b.head.WriteString(text[:end])
		b.headChars = headCap
		b.pushTail(text[end:], tailCap)
		return
	}
	b.pushTail(text, tailCap)
}
func (b *HeadTailBuffer) pushTail(text string, cap int) {
	n := utf8.RuneCountInString(text)
	if n == 0 {
		return
	}
	if n >= cap {
		b.omitted += b.tailChars + n - cap
		from := runeByteOffset(text, n-cap)
		b.tail.Reset()
		b.tail.WriteString(text[from:])
		b.tailChars = cap
		return
	}
	b.tail.WriteString(text)
	b.tailChars += n
	if b.tailChars > 2*cap {
		b.dropTailFront(b.tailChars - cap)
	}
}
func (b *HeadTailBuffer) dropTailFront(chars int) {
	text := b.tail.String()
	end := runeByteOffset(text, chars)
	remaining := text[end:]
	b.tail.Reset()
	b.tail.WriteString(remaining)
	b.tailChars -= chars
	b.omitted += chars
}
func (b *HeadTailBuffer) Finish(max int) string {
	_, tailCap := splitHeadTailCap(max)
	if b.tailChars > tailCap {
		b.dropTailFront(b.tailChars - tailCap)
	}
	if b.omitted == 0 {
		return b.head.String() + b.tail.String()
	}
	return fmt.Sprintf("%s\n[... %d chars omitted ...]\n%s", b.head.String(), b.omitted, b.tail.String())
}
func DescribeFailure(result ExecuteResult) string {
	if result.Error != nil {
		if result.Error.Evalue == "" {
			return result.Error.Ename
		}
		return result.Error.Ename + ": " + result.Error.Evalue
	}
	return strings.TrimRightFunc(result.Stderr, unicode.IsSpace)
}

// EnqueueRequest starts the kernel, admits one request at a time, and owns
// timeout/abort handling for the request once it reaches the wire.
func (m *ReplKernelManager) enqueueRequest(request Request, opts ExecuteOptions, executionTimeoutMS *uint64) (InternalExecuteResult, error) {
	started := time.Now()
	if opts.Signal != nil && opts.Signal.IsAborted() {
		return abortedExecuteResult(started), nil
	}
	startOptions := KernelStartOptions{Signal: opts.Signal}
	if err := m.start(startOptions); err != nil {
		return InternalExecuteResult{}, err
	}
	i := m.inner
	i.guardedMu.Lock()
	shut := i.guarded.lifecycle.isShutDown()
	flushing := i.guarded.flushingSnapshotForDispose
	i.guardedMu.Unlock()
	if shut {
		return InternalExecuteResult{}, fmt.Errorf("Kernel has been shut down")
	}
	if flushing && !opts.Internal {
		return InternalExecuteResult{}, fmt.Errorf("Kernel is shutting down")
	}
	if !opts.ProtocolRepair {
		if err := m.ensureKernelRebootstrapped(opts.Signal); err != nil {
			return InternalExecuteResult{}, err
		}
	}
	if opts.Signal != nil && opts.Signal.IsAborted() {
		return abortedExecuteResult(started), nil
	}
	i.executionQueue.Lock()
	i.guardedMu.Lock()
	repairing := i.guarded.protocolRepair != nil
	i.guardedMu.Unlock()
	if repairing && !opts.ProtocolRepair {
		i.executionQueue.Unlock()
		if err := m.waitForProtocolRepair(opts.Signal); err != nil {
			return InternalExecuteResult{}, err
		}
		return m.enqueueRequest(request, opts, executionTimeoutMS)
	}
	defer i.executionQueue.Unlock()
	if err := m.waitForActiveExecutionToClearForReuse(opts.Signal); err != nil {
		return InternalExecuteResult{}, err
	}
	if opts.Signal != nil && opts.Signal.IsAborted() {
		return abortedExecuteResult(started), nil
	}
	i.guardedMu.Lock()
	shut = i.guarded.lifecycle.isShutDown()
	flushing = i.guarded.flushingSnapshotForDispose
	i.guardedMu.Unlock()
	if shut {
		return InternalExecuteResult{}, fmt.Errorf("Kernel has been shut down")
	}
	if flushing && !opts.Internal {
		return InternalExecuteResult{}, fmt.Errorf("Kernel is shutting down")
	}
	var timeoutSignal *AbortSignal
	var timeoutTimer *time.Timer
	if executionTimeoutMS != nil {
		timeoutSignal = NewAbortSignal()
		timeoutTimer = time.AfterFunc(time.Duration(*executionTimeoutMS)*time.Millisecond, timeoutSignal.Abort)
	}
	result, err := m.executeInner(request, opts, started, timeoutSignal, executionTimeoutMS)
	if timeoutTimer != nil {
		timeoutTimer.Stop()
	}
	if timeoutSignal != nil {
		timeoutSignal.Abort()
	}
	return result, err
}

func (m *ReplKernelManager) executeInner(request Request, opts ExecuteOptions, started time.Time, timeoutSignal *AbortSignal, timeoutMS *uint64) (InternalExecuteResult, error) {
	i := m.inner
	maxChars := DefaultMaxOutputChars
	if opts.MaxOutputChars != nil {
		maxChars = *opts.MaxOutputChars
	}
	id := uuid.NewString()
	signal := mergeSignals(opts.Signal, timeoutSignal)
	opts.Signal = signal
	if signal != nil && signal.IsAborted() {
		return abortedExecuteResult(started), nil
	}
	i.guardedMu.Lock()
	if i.guarded.activeExecution != nil {
		i.guardedMu.Unlock()
		return InternalExecuteResult{}, fmt.Errorf("Kernel already has an active execution")
	}
	bg := i.guarded.pendingBackgroundOutput.String()
	bgChars := i.guarded.pendingBackgroundOutputChars
	trunc := i.guarded.pendingBackgroundOutputTruncated
	i.guarded.pendingBackgroundOutput.Reset()
	i.guarded.pendingBackgroundOutputChars = 0
	i.guarded.pendingBackgroundOutputTruncated = false
	i.guardedMu.Unlock()
	b := &ExecBuffers{status: ExecuteStatusOK}
	b.backgroundOutput.WriteString(bg)
	b.backgroundOutputChars = bgChars
	b.backgroundOutputTruncated = trunc
	namespaceCode := request.Type == "execute"
	restore := request.Type == "restore"
	execution := &activeExecution{requestID: id, started: started, maxChars: maxChars, opts: opts, namespaceCode: namespaceCode, restoresNamespace: restore, buffers: b, done: make(chan struct{}), resultTx: make(chan executionOutcome, 1)}
	i.guardedMu.Lock()
	if i.guarded.activeExecution != nil {
		i.guardedMu.Unlock()
		return InternalExecuteResult{}, fmt.Errorf("Kernel already has an active execution")
	}
	i.guarded.activeExecution = execution
	i.guardedMu.Unlock()
	frame, err := request.ToJSON()
	if err != nil {
		i.guardedMu.Lock()
		i.guarded.activeExecution = nil
		i.guardedMu.Unlock()
		return InternalExecuteResult{}, err
	}
	var object map[string]json.RawMessage
	if err = json.Unmarshal(frame, &object); err != nil {
		i.guardedMu.Lock()
		if i.guarded.activeExecution == execution {
			i.guarded.activeExecution = nil
		}
		i.guardedMu.Unlock()
		return InternalExecuteResult{}, err
	}
	idJSON, _ := json.Marshal(id)
	object["id"] = idJSON
	frame, err = json.Marshal(object)
	if err != nil {
		return InternalExecuteResult{}, err
	}
	writeDone := make(chan error, 1)
	go func() { writeDone <- i.writeLine(frame) }()
	if signal != nil || (opts.CellTimeoutMS != nil && *opts.CellTimeoutMS > 0) {
		go func() {
			var cancelled <-chan struct{}
			if signal != nil {
				cancelled = signal.Cancelled()
			}
			var cellTimeout <-chan time.Time
			if opts.CellTimeoutMS != nil && *opts.CellTimeoutMS > 0 {
				timer := time.NewTimer(time.Duration(*opts.CellTimeoutMS) * time.Millisecond)
				defer timer.Stop()
				cellTimeout = timer.C
			}
			select {
			case <-cancelled:
				if timeoutSignal != nil && timeoutSignal.IsAborted() {
					i.guardedMu.Lock()
					if i.guarded.activeExecution == execution {
						execution.buffersMu.Lock()
						execution.buffers.timedOutAfterMS = uint64Ptr(*timeoutMS)
						execution.buffersMu.Unlock()
					}
					i.guardedMu.Unlock()
				}
			case <-cellTimeout:
				execution.buffersMu.Lock()
				execution.buffers.timedOutAfterMS = uint64Ptr(*opts.CellTimeoutMS)
				execution.buffersMu.Unlock()
			case <-execution.done:
				return
			}
			timer := time.NewTimer(time.Duration(KernelAbortGraceMS) * time.Millisecond)
			defer timer.Stop()
			go func() { _ = i.interrupt(&id) }()
			select {
			case <-timer.C:
				i.forceAbort(execution)
			case <-execution.done:
			}
		}()
	}
	for {
		select {
		case err = <-writeDone:
			if err != nil {
				i.guardedMu.Lock()
				if i.guarded.activeExecution == execution {
					i.guarded.activeExecution = nil
				}
				i.guardedMu.Unlock()
				return InternalExecuteResult{}, err
			}
			writeDone = nil
		case outcome := <-execution.resultTx:
			if outcome.result.ResultValue().Status == ExecuteStatusAborted {
				i.guardedMu.Lock()
				i.guarded.lifecycle.transition(lifecycleDefunctValue())
				i.guardedMu.Unlock()
				remove(i)
				i.cleanupResources(SignalKill)
			} else if writeDone != nil {
				if err := <-writeDone; err != nil {
					return InternalExecuteResult{}, err
				}
			}
			return outcome.result, outcome.err
		case <-execution.done:
			select {
			case outcome := <-execution.resultTx:
				if outcome.result.ResultValue().Status == ExecuteStatusAborted {
					i.guardedMu.Lock()
					i.guarded.lifecycle.transition(lifecycleDefunctValue())
					i.guardedMu.Unlock()
					remove(i)
					i.cleanupResources(SignalKill)
				} else if writeDone != nil {
					if err := <-writeDone; err != nil {
						return InternalExecuteResult{}, err
					}
				}
				return outcome.result, outcome.err
			default:
				return InternalExecuteResult{}, fmt.Errorf("Kernel has been shut down")
			}
		}
		if writeDone == nil {
			select {
			case outcome := <-execution.resultTx:
				if outcome.result.ResultValue().Status == ExecuteStatusAborted {
					i.guardedMu.Lock()
					i.guarded.lifecycle.transition(lifecycleDefunctValue())
					i.guardedMu.Unlock()
					remove(i)
					i.cleanupResources(SignalKill)
				} else if writeDone != nil {
					if err := <-writeDone; err != nil {
						return InternalExecuteResult{}, err
					}
				}
				return outcome.result, outcome.err
			case <-execution.done:
				continue
			}
		}
	}
}
