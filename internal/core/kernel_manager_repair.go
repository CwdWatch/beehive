package core

import (
	"fmt"
	"sync/atomic"
)

const RepairStepTimeoutMS uint64 = REPAIR_STEP_TIMEOUT_MS

type RepairOwner struct{ Superseded atomic.Bool }
type RepairHandle struct {
	Owner *RepairOwner
	Slot  *MemoSlot
}

func (i *Inner) startStale(generation uint64) bool {
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	return i.guarded.lifecycle.generation() != generation
}
func (i *Inner) currentGeneration() uint64 {
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	return i.guarded.lifecycle.generation()
}
func (i *Inner) failProtocolFrame(generation uint64, diagnostic string) {
	message := "Kernel protocol error: " + diagnostic
	i.guardedMu.Lock()
	if i.guarded.lifecycle.generation() != generation {
		i.guardedMu.Unlock()
		return
	}
	starting := i.guarded.lifecycle.startingMut()
	var ready chan ProtocolReadyResult
	if starting != nil {
		starting.protocolError = &message
		ready = starting.readyTx
		starting.readyTx = nil
	}
	execution := i.guarded.activeExecution
	i.guarded.activeExecution = nil
	i.guardedMu.Unlock()
	i.appendDiagnostic(diagnostic)
	if ready != nil {
		select {
		case ready <- ProtocolReadyResult{err: fmt.Errorf("%s", message)}:
		default:
		}
	}
	i.rejectDetachedExecution(execution, message)
	i.repairMu.Lock()
	i.guardedMu.Lock()
	if i.shutdownMemo != nil || !i.guarded.lifecycle.isRunning() || i.guarded.lifecycle.generation() != generation {
		i.guardedMu.Unlock()
		i.repairMu.Unlock()
		return
	}
	existing := i.guarded.protocolRepair
	if existing != nil {
		existing.Owner.Superseded.Store(true)
		i.guardedMu.Unlock()
		i.repairMu.Unlock()
		i.appendDiagnostic("replacement kernel corrupted during protocol repair; giving up")
		i.guardedMu.Lock()
		snapshotSuspect := i.guarded.pendingRestore
		i.guardedMu.Unlock()
		i.killChildToIdleGeneration(generation, restorePending)
		if snapshotSuspect {
			i.guardedMu.Lock()
			i.guarded.pendingRestore = false
			i.guarded.restoreIncomplete = false
			i.guardedMu.Unlock()
		}
		return
	}
	owner := &RepairOwner{}
	handle := &RepairHandle{Owner: owner, Slot: NewMemoSlot()}
	i.guarded.protocolRepair = handle
	i.guardedMu.Unlock()
	i.repairMu.Unlock()
	go func() {
		i.repairProtocolChild(generation, owner)
		i.guardedMu.Lock()
		current := i.guarded.protocolRepair == handle
		i.guardedMu.Unlock()
		if current && !owner.Superseded.Load() {
			handle.Slot.finish(nil)
		} else {
			handle.Slot.finish(fmt.Errorf("protocol repair superseded"))
		}
		i.guardedMu.Lock()
		if i.guarded.protocolRepair == handle {
			i.guarded.protocolRepair = nil
		}
		i.guardedMu.Unlock()
	}()
}
func (i *Inner) repairProtocolChild(generation uint64, owner *RepairOwner) {
	if i.startStale(generation) {
		return
	}
	i.guardedMu.Lock()
	shut := i.guarded.lifecycle.isShutDown()
	i.guardedMu.Unlock()
	if shut {
		return
	}
	if !i.killChildToIdle(generation, owner) {
		return
	}
	if e := (&ReplKernelManager{inner: i}).start(KernelStartOptions{repairOwner: owner}); e != nil {
		i.finishFailedProtocolRepair(owner, e.Error())
		return
	}
	generation = i.currentGeneration()
	if i.startStale(generation) {
		i.finishFailedProtocolRepair(owner, "")
		return
	}
	i.guardedMu.Lock()
	running := i.guarded.lifecycle.isRunning()
	i.guardedMu.Unlock()
	if !running {
		i.finishFailedProtocolRepair(owner, "")
		return
	}
	restored := i.performRestore(true)
	i.guardedMu.Lock()
	running = i.guarded.lifecycle.isRunning()
	i.guardedMu.Unlock()
	if i.startStale(generation) || !running {
		i.finishFailedProtocolRepair(owner, "")
		return
	}
	if i.options.Snapshot != nil && restored == nil {
		if i.repairSuperseded(owner) {
			return
		}
		i.appendDiagnostic("protocol repair restore failed; discarding replacement kernel")
		i.killChildToIdleGeneration(generation, restoreFailed)
		return
	}
	if i.options.BootstrapCode == nil {
		return
	}
	if !i.bootstrapRepairedKernel(*i.options.BootstrapCode, generation) {
		if i.repairSuperseded(owner) {
			return
		}
		i.appendDiagnostic("protocol repair bootstrap failed; discarding replacement kernel")
		i.killChildToIdleGeneration(generation, restorePending)
	}
}
func (i *Inner) repairSuperseded(owner *RepairOwner) bool {
	if owner.Superseded.Load() {
		return true
	}
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	return i.guarded.protocolRepair == nil || i.guarded.protocolRepair.Owner != owner
}
func (i *Inner) bootstrapRepairedKernel(code string, generation uint64) bool {
	timeout := REPAIR_STEP_TIMEOUT_MS
	result, err := i.enqueueRequest(Request{Type: "execute", Code: code}, ExecuteOptions{Internal: true, ProtocolRepair: true}, &timeout)
	if err != nil {
		i.appendDiagnostic("protocol repair bootstrap error: " + err.Error())
		return false
	}
	r := result.ResultValue()
	if r.Status == ExecuteStatusOK {
		i.guardedMu.Lock()
		current := i.guarded.lifecycle.generation() == generation && i.guarded.lifecycle.isRunning()
		if current {
			i.guarded.pendingRebootstrap = false
		}
		i.guardedMu.Unlock()
		return current
	}
	detail := r.Stderr
	if r.Error != nil {
		detail = r.Error.Evalue
	}
	i.appendDiagnostic("protocol repair bootstrap failed: " + detail)
	return false
}
func (i *Inner) ensureKernelRebootstrapped(signal *AbortSignal) error {
	i.guardedMu.Lock()
	needsRestore := i.options.Snapshot != nil && i.guarded.pendingRestore
	needsBootstrap := i.options.BootstrapCode != nil && i.guarded.pendingRebootstrap
	repair := i.guarded.protocolRepair != nil
	running := i.guarded.lifecycle.isRunning()
	i.guardedMu.Unlock()
	if (!needsRestore && !needsBootstrap) || repair || !running {
		return nil
	}
	i.repairMu.Lock()
	if i.shutdownMemo != nil {
		i.repairMu.Unlock()
		return nil
	}
	slot := i.rebootstrapMemo
	owner := slot == nil
	if owner {
		slot = NewMemoSlot()
		i.rebootstrapMemo = slot
	}
	i.repairMu.Unlock()
	if owner {
		go func() {
			ok := i.reprovisionFreshKernel()
			var err error
			if !ok {
				err = fmt.Errorf("Kernel bootstrap failed after protocol repair")
			}
			slot.finish(err)
			i.repairMu.Lock()
			if i.rebootstrapMemo == slot {
				i.rebootstrapMemo = nil
			}
			i.repairMu.Unlock()
		}()
	}
	if signal != nil && signal.IsAborted() {
		return nil
	}
	if signal == nil {
		return slot.wait()
	}
	select {
	case <-slot.done:
		return slot.wait()
	case <-signal.Cancelled():
		return nil
	}
}
func (i *Inner) reprovisionFreshKernel() bool {
	i.guardedMu.Lock()
	generation := i.guarded.lifecycle.generation()
	needsRestore := i.options.Snapshot != nil && i.guarded.pendingRestore
	i.guardedMu.Unlock()
	if needsRestore {
		i.performRestore(true)
		i.guardedMu.Lock()
		repair := i.guarded.protocolRepair != nil
		running := i.guarded.lifecycle.isRunning()
		current := i.guarded.lifecycle.generation() == generation
		if current {
			i.guarded.pendingRestore = false
		}
		i.guardedMu.Unlock()
		if repair || !running || !current {
			return false
		}
	}
	if i.options.BootstrapCode == nil {
		return true
	}
	i.guardedMu.Lock()
	needs := i.guarded.pendingRebootstrap
	current := i.guarded.lifecycle.generation() == generation && i.guarded.lifecycle.isRunning()
	i.guardedMu.Unlock()
	if !current {
		return false
	}
	if !needs {
		return true
	}
	ok := i.bootstrapRepairedKernel(*i.options.BootstrapCode, generation)
	if !ok {
		i.killChildToIdleGeneration(generation, restorePending)
	}
	return ok
}
func (i *Inner) killChildToIdle(generation uint64, owner *RepairOwner) bool {
	i.guardedMu.Lock()
	if i.guarded.lifecycle.generation() != generation || !i.guarded.lifecycle.isRunning() ||
		i.guarded.protocolRepair == nil || i.guarded.protocolRepair.Owner != owner || owner.Superseded.Load() {
		i.guardedMu.Unlock()
		return false
	}
	i.guarded.pendingRebootstrap = true
	i.guarded.pendingRestore = true
	i.guarded.lifecycle.transition(lifecycleDiscardingValue())
	i.guardedMu.Unlock()
	remove(i)
	i.cleanupResources(SignalKill)
	i.guardedMu.Lock()
	if i.guarded.lifecycle.generation() == generation+1 && i.guarded.lifecycle.current().kind == lifecycleDiscarding {
		i.guarded.lifecycle.transition(lifecycleIdleValue())
	}
	i.guardedMu.Unlock()
	return true
}

type restoreDisposition bool

const (
	restorePending restoreDisposition = false
	restoreFailed  restoreDisposition = true
)

func (i *Inner) killChildToIdleGeneration(generation uint64, disposition restoreDisposition) {
	i.guardedMu.Lock()
	if i.guarded.lifecycle.generation() != generation || !i.guarded.lifecycle.isRunning() {
		i.guardedMu.Unlock()
		return
	}
	i.guarded.pendingRebootstrap = true
	i.guarded.pendingRestore = disposition != restoreFailed
	if disposition == restoreFailed {
		i.guarded.restoreIncomplete = true
	}
	i.guarded.lifecycle.transition(lifecycleDiscardingValue())
	i.guardedMu.Unlock()
	remove(i)
	i.cleanupResources(SignalKill)
	i.guardedMu.Lock()
	if i.guarded.lifecycle.generation() == generation+1 && i.guarded.lifecycle.current().kind == lifecycleDiscarding {
		i.guarded.lifecycle.transition(lifecycleIdleValue())
	}
	i.guardedMu.Unlock()
}
func (i *Inner) finishFailedProtocolRepair(owner *RepairOwner, message string) {
	if message != "" {
		i.appendDiagnostic("protocol repair start failed: " + message)
	}
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	if owner.Superseded.Load() || i.guarded.protocolRepair == nil || i.guarded.protocolRepair.Owner != owner {
		return
	}
	if i.guarded.lifecycle.isShutDown() {
		i.guarded.lifecycle.transition(lifecycleIdleValue())
	}
}
func (i *Inner) supersedeProtocolRepair() {
	i.guardedMu.Lock()
	handle := i.guarded.protocolRepair
	if handle != nil {
		handle.Owner.Superseded.Store(true)
	}
	i.guardedMu.Unlock()
}
func (i *Inner) waitForProtocolRepair(signal *AbortSignal) error {
	for {
		i.guardedMu.Lock()
		handle := i.guarded.protocolRepair
		i.guardedMu.Unlock()
		if handle == nil {
			return nil
		}
		if signal == nil {
			return handle.Slot.wait()
		}
		if signal.IsAborted() {
			return nil
		}
		select {
		case <-handle.Slot.done:
			if err := handle.Slot.wait(); err != nil {
				return err
			}
		case <-signal.Cancelled():
			return nil
		}
	}
}
