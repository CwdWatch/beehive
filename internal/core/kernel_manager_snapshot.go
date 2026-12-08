package core

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"weak"
)

const snapshotStatTimeout = 250 * time.Millisecond
const overCapSkipReason = "exceeds per-variable snapshot size cap"

type snapshotFreshness uint8

const (
	reuseFreshSnapshot snapshotFreshness = iota
	requireFreshSnapshot
)

type MemoSlot struct {
	done chan struct{}
	once sync.Once
	err  error
}

func NewMemoSlot() *MemoSlot { return &MemoSlot{done: make(chan struct{})} }
func (m *MemoSlot) finish(err error) {
	if m == nil {
		return
	}
	m.once.Do(func() { m.err = err; close(m.done) })
}
func (m *MemoSlot) wait() error {
	if m == nil {
		return nil
	}
	<-m.done
	return m.err
}
func (m *MemoSlot) waitOrAbort(signal *AbortSignal, message string) error {
	if signal == nil {
		return m.wait()
	}
	if signal.IsAborted() {
		return fmt.Errorf("%s", message)
	}
	select {
	case <-m.done:
		return m.wait()
	case <-signal.Cancelled():
		return fmt.Errorf("%s", message)
	}
}
func (i *Inner) captureSnapshot(executionTimeoutMS *uint64, pruneOversized bool, freshness snapshotFreshness) *SnapshotResult {
	if i.options.Snapshot == nil {
		return nil
	}
	i.guardedMu.Lock()
	running := i.guarded.lifecycle.isRunning()
	i.guardedMu.Unlock()
	if !running {
		return nil
	}
	// Background Python work can mutate the namespace without another user cell.
	// Durable checkpoints must not reuse a snapshot based only on cell counts.
	if freshness == reuseFreshSnapshot {
		if fresh := i.freshCapture(pruneOversized); fresh != nil {
			return fresh
		}
	}
	i.guardedMu.Lock()
	before, epoch := i.guarded.userExecutions, i.guarded.freshnessEpoch
	i.guardedMu.Unlock()
	cfg := *i.options.Snapshot
	maxBytes := DefaultSnapshotMaxBytes
	if cfg.MaxBytes != nil {
		maxBytes = *cfg.MaxBytes
	}
	maxVariable := DefaultSnapshotMaxVariableBytes
	if cfg.MaxVariableBytes != nil {
		maxVariable = *cfg.MaxVariableBytes
	}
	req := Request{Type: "snapshot", Path: cfg.Path, ManifestPath: cfg.ManifestPath, MaxBytes: maxBytes, MaxVariableBytes: maxVariable, PruneOversized: pruneOversized}
	result, err := i.enqueueRequest(req, ExecuteOptions{Internal: true}, executionTimeoutMS)
	if err != nil {
		i.appendDiagnostic("state snapshot error: " + err.Error())
		return nil
	}
	r := result.ResultValue()
	if r.Status != ExecuteStatusOK {
		label := "failed"
		if r.Status == ExecuteStatusAborted {
			label = "timed out"
		}
		i.appendDiagnostic("state snapshot " + label + ": " + DescribeFailure(r))
		return nil
	}
	done := result.DoneFields()
	if len(done) == 0 {
		i.appendDiagnostic("state snapshot failed: no done fields")
		return nil
	}
	saved := asStringArray(done, "saved")
	skipped := asReasonArray(done, "skipped")
	pruned := asStringArray(done, "pruned")
	var prunedOpt *[]string
	if len(pruned) > 0 {
		prunedOpt = &pruned
	}
	obj := decodeJSONMap(done)
	var size uint64
	_ = json.Unmarshal(obj["bytes"], &size)
	committed := SnapshotResult{Saved: saved, Skipped: skipped, Pruned: prunedOpt, Bytes: size, Path: cfg.Path}
	i.guardedMu.Lock()
	i.guarded.captureSequence++
	seq := i.guarded.captureSequence
	i.guardedMu.Unlock()
	i.recordCaptureFreshness(cfg, committed, before, epoch, seq)
	return &committed
}
func (i *Inner) freshCapture(pruneOversized bool) *SnapshotResult {
	// A running request may already have changed the namespace without settling.
	// Hold the queue while checking freshness so no request can start meanwhile.
	if !i.executionQueue.TryLock() {
		return nil
	}
	defer i.executionQueue.Unlock()
	i.guardedMu.Lock()
	users, memo := i.guarded.userExecutions, i.guarded.captureFreshness
	i.guardedMu.Unlock()
	if memo == nil || users != memo.userExecutions || pruneOversized && memo.liveOverCap || i.options.Snapshot == nil {
		return nil
	}
	payload, manifest := statsAfterCommit(&i.freshnessStatClaim, *i.options.Snapshot, manifestStatOf)
	if payload == nil || manifest == nil || !sameManifestStat(payload, memo.payloadStat) || !sameManifestStat(manifest, memo.manifestStat) {
		return nil
	}
	i.guardedMu.Lock()
	valid := i.guarded.freshnessEpoch == memo.epoch && i.guarded.userExecutions == memo.userExecutions
	i.guardedMu.Unlock()
	if !valid {
		return nil
	}
	result := cloneSnapshotResult(memo.result)
	result.Pruned = nil
	return &result
}
func (i *Inner) recordCaptureFreshness(cfg KernelSnapshotConfig, result SnapshotResult, users, epoch, sequence uint64) {
	payload, manifest := statsAfterCommit(&i.freshnessStatClaim, cfg, manifestStatOf)
	liveOverCap := false
	for _, skip := range result.Skipped {
		if skip.Reason != overCapSkipReason {
			continue
		}
		pruned := false
		if result.Pruned != nil {
			for _, name := range *result.Pruned {
				if name == skip.Name {
					pruned = true
					break
				}
			}
		}
		if !pruned {
			liveOverCap = true
			break
		}
	}
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	if payload != nil && manifest != nil && i.guarded.freshnessEpoch == epoch && i.guarded.captureSequence == sequence {
		i.guarded.captureFreshness = &CaptureFreshness{userExecutions: users, epoch: epoch, payloadStat: payload, manifestStat: manifest, result: cloneSnapshotResult(result), liveOverCap: liveOverCap}
	}
}
func cloneSnapshotResult(result SnapshotResult) SnapshotResult {
	result.Saved = slices.Clone(result.Saved)
	result.Skipped = slices.Clone(result.Skipped)
	if result.Pruned != nil {
		pruned := slices.Clone(*result.Pruned)
		result.Pruned = &pruned
	}
	return result
}
func (i *Inner) performRestore(protocolRepair bool) *RestoreResult {
	if i.options.Snapshot == nil {
		return nil
	}
	i.guardedMu.Lock()
	generation := i.guarded.lifecycle.generation()
	i.guardedMu.Unlock()
	cfg := *i.options.Snapshot
	if !protocolRepair {
		stat := manifestStatOf(cfg.ManifestPath)
		i.guardedMu.Lock()
		if i.guarded.lifecycle.generation() == generation {
			i.guarded.restoredManifestStat = stat
			i.guarded.restoredManifestStatSet = true
		}
		i.guardedMu.Unlock()
	}
	maxBytes := DefaultSnapshotMaxBytes
	if cfg.MaxBytes != nil {
		maxBytes = *cfg.MaxBytes
	}
	maxVariable := DefaultSnapshotMaxVariableBytes
	if cfg.MaxVariableBytes != nil {
		maxVariable = *cfg.MaxVariableBytes
	}
	req := Request{Type: "restore", Path: cfg.Path, MaxBytes: maxBytes, MaxVariableBytes: maxVariable}
	timeout := RestoreExecutionTimeoutMS
	if protocolRepair {
		timeout = REPAIR_STEP_TIMEOUT_MS
	}
	out, err := i.enqueueRequest(req, ExecuteOptions{Internal: true, ProtocolRepair: protocolRepair}, &timeout)
	if !protocolRepair {
		i.guardedMu.Lock()
		if i.guarded.lifecycle.generation() == generation {
			hold := i.guarded.completedExecutions
			i.guarded.restoreBootHold = &hold
		}
		i.guardedMu.Unlock()
	}
	if err != nil {
		i.appendDiagnostic("state restore error: " + err.Error())
		i.setRestoreFailure(protocolRepair, generation)
		return nil
	}
	r := out.ResultValue()
	if r.Status != ExecuteStatusOK {
		label := "failed"
		if r.Status == ExecuteStatusAborted {
			label = "timed out"
		}
		i.appendDiagnostic("state restore " + label + ": " + DescribeFailure(r))
		i.setRestoreFailure(protocolRepair, generation)
		return nil
	}
	fields := out.DoneFields()
	if len(fields) == 0 {
		i.appendDiagnostic("state restore failed: no done fields")
		i.guardedMu.Lock()
		if i.guarded.lifecycle.generation() == generation {
			i.guarded.pendingRestore = false
			i.guarded.restoreIncomplete = true
		}
		i.guardedMu.Unlock()
		return nil
	}
	failed := asReasonArray(fields, "failed")
	restored := asStringArray(fields, "restored")
	i.guardedMu.Lock()
	if i.guarded.lifecycle.generation() == generation {
		i.guarded.pendingRestore = false
		i.guarded.restoreIncomplete = len(failed) > 0
	}
	i.guardedMu.Unlock()
	return &RestoreResult{Restored: restored, Failed: failed, Path: cfg.Path}
}
func (i *Inner) setRestoreFailure(protocolRepair bool, generation uint64) {
	if protocolRepair {
		return
	}
	i.guardedMu.Lock()
	if i.guarded.lifecycle.generation() == generation {
		i.guarded.pendingRestore = true
		i.guarded.restoreIncomplete = true
	}
	i.guardedMu.Unlock()
}
func (i *Inner) markRestoredNamespaceFresh() {
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	if !i.guarded.restoredManifestStatSet {
		return
	}
	stat := i.guarded.restoredManifestStat
	i.guarded.restoredManifestStat = nil
	i.guarded.restoredManifestStatSet = false
	completed := i.guarded.completedExecutions
	i.guarded.restoredNamespaceSkip = &RestoredNamespaceSkip{manifestStat: stat, completedExecutions: completed}
}
func (i *Inner) consumeRestoredSnapshotSkip() bool {
	i.guardedMu.Lock()
	skip := i.guarded.restoredNamespaceSkip
	i.guarded.restoredNamespaceSkip = nil
	completed := i.guarded.completedExecutions
	i.guardedMu.Unlock()
	if skip == nil || completed != skip.completedExecutions || i.options.Snapshot == nil {
		return false
	}
	current := manifestStatOf(i.options.Snapshot.ManifestPath)
	return sameManifestStat(current, skip.manifestStat)
}
func (i *Inner) scheduleSnapshot() {
	if i.options.Snapshot == nil {
		return
	}
	cfg := *i.options.Snapshot
	debounce := DefaultSnapshotDebounceMS
	if cfg.DebounceMS != nil {
		debounce = *cfg.DebounceMS
	}
	i.snapshotTimerMu.Lock()
	if i.snapshotTimer != nil {
		i.snapshotTimer.Stop()
	}
	weakInner := weak.Make(i)
	i.snapshotTimer = time.AfterFunc(time.Duration(debounce)*time.Millisecond, func() {
		inner := weakInner.Value()
		if inner == nil || inner.consumeRestoredSnapshotSkip() {
			return
		}
		inner.guardedMu.Lock()
		hold, completed := inner.guarded.restoreBootHold, inner.guarded.completedExecutions
		inner.guardedMu.Unlock()
		if hold != nil && completed <= *hold+1 {
			return
		}
		timeout := SnapshotExecutionTimeoutMS
		inner.captureSnapshot(&timeout, false, reuseFreshSnapshot)
	})
	i.snapshotTimerMu.Unlock()
}
func (i *Inner) flushSnapshotForDispose() {
	i.flushMu.Lock()
	slot := i.flushMemo
	owner := slot == nil
	if owner {
		slot = NewMemoSlot()
		i.flushMemo = slot
	}
	i.flushMu.Unlock()
	if owner {
		i.runSnapshotFlushForDispose()
		slot.finish(nil)
		i.flushMu.Lock()
		if i.flushMemo == slot {
			i.flushMemo = nil
		}
		i.flushMu.Unlock()
	} else {
		_ = slot.wait()
	}
}
func (i *Inner) runSnapshotFlushForDispose() {
	if i.options.Snapshot == nil {
		return
	}
	i.guardedMu.Lock()
	if !i.guarded.lifecycle.isRunning() || i.guarded.pendingRestore || i.guarded.restoreIncomplete {
		i.guardedMu.Unlock()
		return
	}
	i.guarded.flushingSnapshotForDispose = true
	active := i.guarded.activeExecution
	i.guardedMu.Unlock()
	defer func() { i.guardedMu.Lock(); i.guarded.flushingSnapshotForDispose = false; i.guardedMu.Unlock() }()
	if active != nil {
		_ = active.interrupt(nil)
	}
	deadline := time.Now().Add(time.Duration(SnapshotExecutionTimeoutMS) * time.Millisecond)
	for !i.executionQueue.TryLock() {
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	i.executionQueue.Unlock()
	timeout := SnapshotExecutionTimeoutMS
	i.captureSnapshot(&timeout, false, requireFreshSnapshot)
}
func statsAfterCommit(claim *atomic.Bool, cfg KernelSnapshotConfig, stat func(string) *ManifestStat) (*ManifestStat, *ManifestStat) {
	if claim.Swap(true) {
		return nil, nil
	}
	result := make(chan [2]*ManifestStat, 1)
	go func() {
		defer claim.Store(false)
		result <- [2]*ManifestStat{stat(cfg.Path), stat(cfg.ManifestPath)}
	}()
	timer := time.NewTimer(snapshotStatTimeout)
	defer timer.Stop()
	select {
	case pair := <-result:
		return pair[0], pair[1]
	case <-timer.C:
		return nil, nil
	}
}
func manifestStatOf(path string) *ManifestStat {
	st, e := os.Stat(path)
	if e != nil {
		return nil
	}
	return &ManifestStat{mtime: st.ModTime(), size: uint64(st.Size())}
}
func sameManifestStat(a, b *ManifestStat) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.size == b.size && a.mtime.Equal(b.mtime)
}
func asStringArray(fields json.RawMessage, key string) []string {
	obj := decodeJSONMap(fields)
	var values []json.RawMessage
	if json.Unmarshal(obj[key], &values) != nil {
		return []string{}
	}
	out := []string{}
	for _, raw := range values {
		var value *string
		if json.Unmarshal(raw, &value) == nil && value != nil {
			out = append(out, *value)
		}
	}
	return out
}
func asReasonArray(fields json.RawMessage, key string) []SnapshotSkip {
	obj := decodeJSONMap(fields)
	var values []json.RawMessage
	if json.Unmarshal(obj[key], &values) != nil {
		return []SnapshotSkip{}
	}
	out := []SnapshotSkip{}
	for _, raw := range values {
		entry := decodeJSONMap(raw)
		name, ok := kernelRawString(entry, "name")
		if !ok {
			continue
		}
		reason, _ := kernelRawString(entry, "reason")
		out = append(out, SnapshotSkip{Name: name, Reason: reason})
	}
	return out
}
