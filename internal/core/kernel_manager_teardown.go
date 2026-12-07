package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/google/uuid"
)

const kernelShutdownTimeoutMS uint64 = 5000
const hostRequestShutdownTimeoutMS uint64 = kernelShutdownTimeoutMS

func (i *Inner) shutdown(opts KernelShutdownOptions) (bool, error) {
	i.repairMu.Lock()
	slot := i.shutdownMemo
	if slot != nil {
		i.repairMu.Unlock()
		_ = slot.wait()
		return false, nil
	}
	slot = NewMemoSlot()
	i.shutdownMemo = slot
	i.repairMu.Unlock()
	i.supersedeProtocolRepair()
	performed := i.performShutdown(opts)
	slot.finish(nil)
	i.repairMu.Lock()
	if i.shutdownMemo == slot {
		i.shutdownMemo = nil
	}
	i.repairMu.Unlock()
	return performed, nil
}
func (i *Inner) shutdownForCleanup(opts KernelShutdownOptions) (bool, error) { return i.shutdown(opts) }
func (i *Inner) performShutdown(opts KernelShutdownOptions) bool {
	i.guardedMu.Lock()
	if i.guarded.lifecycle.isShutDown() {
		grace := i.guarded.lifecycle.gracefulShutdownInFlight()
		if i.guarded.lifecycle.current().kind == lifecycleDiscarding {
			i.guarded.lifecycle.transition(lifecycleDefunctValue())
		}
		i.guardedMu.Unlock()
		remove(i)
		if grace {
			return false
		}
		i.cleanupResources(SignalTerm)
		return true
	}
	generation := i.guarded.lifecycle.generation()
	running := i.guarded.lifecycle.isRunning()
	i.guardedMu.Unlock()
	if opts.Snapshot {
		i.flushSnapshotForDispose()
		if i.startStale(generation) {
			return false
		}
	}
	i.guardedMu.Lock()
	if i.guarded.lifecycle.generation() != generation || i.guarded.lifecycle.isShutDown() {
		i.guardedMu.Unlock()
		return false
	}
	i.guarded.lifecycle.transition(lifecycleShuttingDownWith(generation))
	i.guardedMu.Unlock()
	remove(i)
	if opts.DrainHostRequests {
		done := make(chan struct{})
		go func() { i.hostRequests.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Duration(hostRequestShutdownTimeoutMS) * time.Millisecond):
		}
	}
	id := ""
	if running && !i.startStale(generation) {
		i.childMu.Lock()
		child := i.child
		i.childMu.Unlock()
		if child != nil {
			id = uuid.NewString()
			i.guardedMu.Lock()
			if i.guarded.lifecycle.generation() != generation || i.guarded.lifecycle.current().kind != lifecycleShuttingDown {
				i.guardedMu.Unlock()
				return false
			}
			done := make(chan struct{})
			cleanup := make(chan struct{})
			i.guarded.pendingDoneWaiters[id] = done
			i.guarded.shutdownCleanup = cleanup
			write := i.writeProtocolFrame
			i.guardedMu.Unlock()
			frame, _ := json.Marshal(map[string]any{"type": "shutdown", "id": id})
			sent := false
			if write == nil {
				i.appendDiagnostic("failed to send shutdown request: Kernel stdin is not connected")
			} else {
				writeResult := make(chan error, 1)
				go func() { writeResult <- write(frame) }()
				select {
				case err := <-writeResult:
					if err != nil {
						i.appendDiagnostic(fmt.Sprintf("failed to send shutdown request: %v", err))
					} else {
						sent = true
					}
				case <-cleanup:
				case <-time.After(time.Duration(kernelShutdownTimeoutMS) * time.Millisecond):
					i.appendDiagnostic("timed out sending shutdown request")
				}
			}
			if sent {
				failed := false
				select {
				case <-done:
				case <-child.exit:
				case <-cleanup:
					failed = true
				case <-time.After(time.Duration(kernelShutdownTimeoutMS) * time.Millisecond):
					failed = true
					i.appendDiagnostic(fmt.Sprintf("graceful shutdown failed (killing instead): Kernel did not shut down within %dms", kernelShutdownTimeoutMS))
				}
				if !failed {
					select {
					case <-child.exit:
					case <-cleanup:
					case <-time.After(time.Duration(kernelShutdownTimeoutMS) * time.Millisecond):
					}
				}
			}
			i.guardedMu.Lock()
			if i.guarded.shutdownCleanup == cleanup {
				i.guarded.shutdownCleanup = nil
			}
			i.guardedMu.Unlock()
		}
	}
	if id != "" {
		i.guardedMu.Lock()
		delete(i.guarded.pendingDoneWaiters, id)
		i.guardedMu.Unlock()
	}
	i.guardedMu.Lock()
	current := i.guarded.lifecycle.current()
	if current.kind == lifecycleShuttingDown && current.shutdownGeneration == generation {
		i.guarded.lifecycle.transition(lifecycleDefunctValue())
	}
	i.guardedMu.Unlock()
	if !i.startStale(generation) {
		i.cleanupResources(SignalTerm)
		return true
	}
	return false
}
func (i *Inner) cleanupResources(killSignal Signal) {
	i.guardedMu.Lock()
	i.guarded.lifecycle.invalidateStarts()
	if i.snapshotTimer != nil {
		i.snapshotTimer.Stop()
		i.snapshotTimer = nil
	}
	i.guarded.lateHandlers = nil
	if i.guarded.shutdownCleanup != nil {
		close(i.guarded.shutdownCleanup)
		i.guarded.shutdownCleanup = nil
	}
	for _, waiter := range i.guarded.pendingDoneWaiters {
		close(waiter)
	}
	i.guarded.pendingDoneWaiters = map[string]chan struct{}{}
	// Dispatch removes a waiter under this lock before delivering its reply.
	// Only channels still in the maps belong to cleanup and may be closed here.
	for _, waiters := range []map[string]chan json.RawMessage{
		i.guarded.bashActivityWaiters, i.guarded.factoryActivityWaiters, i.guarded.mcpStatusWaiters,
	} {
		for _, waiter := range waiters {
			close(waiter)
		}
	}
	i.guarded.bashActivityWaiters = map[string]chan json.RawMessage{}
	i.guarded.factoryActivityWaiters = map[string]chan json.RawMessage{}
	i.guarded.mcpStatusWaiters = map[string]chan json.RawMessage{}
	hadBackground := len(i.guarded.backgroundBashHandles) > 0
	i.guarded.backgroundBashHandles = map[string]int32{}
	i.guarded.pendingBackgroundOutput.Reset()
	i.guarded.pendingBackgroundOutputChars = 0
	i.guarded.pendingBackgroundOutputTruncated = false
	i.guardedMu.Unlock()
	if hadBackground {
		i.notifyBackgroundWorkSettled()
	}
	i.rejectActiveExecution("Kernel has been shut down")
	i.childMu.Lock()
	child := i.child
	i.child = nil
	i.childMu.Unlock()
	if child != nil {
		if child.stdin != nil {
			_ = child.stdin.Close()
		}
		if child.pid > 0 {
			if child.cmd != nil && child.cmd.Process != nil {
				var signal os.Signal = os.Kill
				if killSignal == SignalTerm {
					signal = syscall.SIGTERM
				}
				err := child.cmd.Process.Signal(signal)
				if err == nil || errors.Is(err, os.ErrProcessDone) {
					RecordOrphanProcessState(child.pid, false)
				}
			}
			ReapKernelOrphanProcesses(child.pid)
		}
	}
}
