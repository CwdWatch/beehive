package core

import (
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"io"
	"os/exec"
	"strings"
	"time"
)

// KernelStartOptions carries cancellation and progress reporting into bootstrap.
type KernelStartOptions struct {
	Signal              *AbortSignal
	OnBootstrapProgress func(string)
	Python              *string
	waitForOwner        bool
	repairOwner         *RepairOwner
}

type ChildHandle struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	pid        int
	generation uint64
	exited     chan error
	exit       chan struct{}
	stderrDone chan struct{}
}

// NewReplKernelManager constructs a manager whose state and child are scoped to one session.
func NewReplKernelManager(options KernelManagerOptions) *ReplKernelManager {
	return &ReplKernelManager{inner: NewInner(options)}
}
func (m *ReplKernelManager) start(options KernelStartOptions) error {
	i := m.inner
	if options.Signal != nil && options.Signal.IsAborted() {
		return fmt.Errorf("Kernel startup aborted")
	}
	for {
		i.guardedMu.Lock()
		handle := i.guarded.protocolRepair
		if options.repairOwner != nil {
			if handle == nil || handle.Owner != options.repairOwner || options.repairOwner.Superseded.Load() {
				i.guardedMu.Unlock()
				return fmt.Errorf("protocol repair superseded")
			}
			break
		}
		if handle == nil {
			break
		}
		i.guardedMu.Unlock()
		if err := handle.Slot.waitOrAbort(options.Signal, "Kernel startup aborted"); err != nil {
			return err
		}
	}
	state := i.guarded.lifecycle.current()
	if starting := i.guarded.lifecycle.startingMut(); starting != nil {
		slot := starting.start
		i.guardedMu.Unlock()
		if slot == nil {
			return nil
		}
		return slot.waitOrAbort(options.Signal, "Kernel startup aborted")
	}
	if state.kind != lifecycleIdle {
		i.guardedMu.Unlock()
		return nil
	}
	slot := NewMemoSlot()
	i.guarded.lifecycle.transition(lifecycleStartingWith(slot))
	i.guardedMu.Unlock()
	ownerOptions := KernelStartOptions{OnBootstrapProgress: options.OnBootstrapProgress, Python: options.Python}
	if options.waitForOwner {
		ownerOptions.Signal = options.Signal
	}
	go func() {
		var startErr error
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					startErr = fmt.Errorf("kernel startup panicked: %v", recovered)
				}
			}()
			startErr = i.doStart(ownerOptions)
		}()
		i.guardedMu.Lock()
		if startErr != nil {
			if starting := i.guarded.lifecycle.startingMut(); starting != nil && starting.start == slot {
				i.guarded.lifecycle.transition(lifecycleIdleValue())
			}
		}
		i.guardedMu.Unlock()
		slot.finish(startErr)
	}()
	if options.waitForOwner {
		return slot.wait()
	}
	return slot.waitOrAbort(options.Signal, "Kernel startup aborted")
}
func (m *ReplKernelManager) Start(options KernelStartOptions) error { return m.start(options) }
func (m *ReplKernelManager) isRunning() bool {
	m.inner.guardedMu.Lock()
	defer m.inner.guardedMu.Unlock()
	return m.inner.guarded.lifecycle.isRunning()
}
func (m *ReplKernelManager) IsRunning() bool { return m.isRunning() }
func (m *ReplKernelManager) isDefunct() bool {
	m.inner.guardedMu.Lock()
	defer m.inner.guardedMu.Unlock()
	return m.inner.guarded.lifecycle.current().kind == lifecycleDefunct
}
func (m *ReplKernelManager) IsDefunct() bool         { return m.isDefunct() }
func (m *ReplKernelManager) ownerSessionID() *string { return m.inner.options.SessionID }
func (m *ReplKernelManager) backgroundBashHandleCount() int {
	m.inner.guardedMu.Lock()
	defer m.inner.guardedMu.Unlock()
	return len(m.inner.guarded.backgroundBashHandles)
}
func (m *ReplKernelManager) processID() *int {
	m.inner.childMu.Lock()
	defer m.inner.childMu.Unlock()
	if m.inner.child == nil {
		return nil
	}
	pid := m.inner.child.pid
	return &pid
}
func (m *ReplKernelManager) kernelStderr() string { return m.inner.kernelStderr() }
func (m *ReplKernelManager) Execute(code string, options ExecuteOptions) (ExecuteResult, error) {
	return m.executeBounded(code, options, nil)
}
func (m *ReplKernelManager) kill() {
	m.inner.supersedeProtocolRepair()
	m.inner.guardedMu.Lock()
	m.inner.guarded.lifecycle.transition(lifecycleDefunctValue())
	m.inner.guardedMu.Unlock()
	remove(m.inner)
	m.inner.cleanupResources(SignalKill)
}
func (m *ReplKernelManager) Kill() { m.kill() }
func (m *ReplKernelManager) shutdown(options KernelShutdownOptions) (bool, error) {
	return m.inner.shutdown(options)
}
func (m *ReplKernelManager) Shutdown(options KernelShutdownOptions) (bool, error) {
	return m.shutdown(options)
}
func (m *ReplKernelManager) snapshotState() *SnapshotResult {
	return m.captureSnapshot(nil, false, reuseFreshSnapshot)
}
func (m *ReplKernelManager) pruneOversizedVariables() *SnapshotResult {
	timeout := SNAPSHOT_EXECUTION_TIMEOUT_MS
	return m.captureSnapshot(&timeout, true, requireFreshSnapshot)
}
func (m *ReplKernelManager) restoreState() *RestoreResult { return m.performRestore(false) }
func (m *ReplKernelManager) markRestoredNamespaceFresh()  { m.inner.markRestoredNamespaceFresh() }

func (m *ReplKernelManager) executeBounded(code string, opts ExecuteOptions, timeout *uint64) (ExecuteResult, error) {
	if err := m.waitForProtocolRepair(opts.Signal); err != nil {
		return ExecuteResult{}, err
	}
	r, err := m.enqueueRequest(Request{Type: "execute", Code: code}, opts, timeout)
	if err != nil {
		return ExecuteResult{}, err
	}
	result := r.ResultValue()
	if result.Status == ExecuteStatusOK {
		m.scheduleSnapshot()
	}
	return result, nil
}
func (m *ReplKernelManager) bashActivity(action string, activityID *string, lines int) (json.RawMessage, error) {
	if !m.isRunning() {
		return nil, fmt.Errorf("Kernel is not running")
	}
	if action != "list" && action != "tail" && action != "kill" {
		return nil, fmt.Errorf("unknown bash activity action")
	}
	if action != "list" && (activityID == nil || strings.TrimSpace(*activityID) == "") {
		return nil, fmt.Errorf("bash activity tail/kill requires string activityId")
	}
	if action == "tail" && (lines < 1 || lines > 200) {
		return nil, fmt.Errorf("lines must be an integer between 1 and 200")
	}
	id := uuid.NewString()
	reply := make(chan json.RawMessage, 1)
	m.inner.guardedMu.Lock()
	if !m.inner.guarded.lifecycle.isRunning() {
		m.inner.guardedMu.Unlock()
		return nil, fmt.Errorf("Kernel is not running")
	}
	m.inner.guarded.bashActivityWaiters[id] = reply
	writeFrame := m.inner.writeProtocolFrame
	m.inner.guardedMu.Unlock()
	frame, _ := json.Marshal(map[string]any{"type": "bash_activity", "id": id, "action": action, "activityId": activityID, "lines": lines})
	if err := writeCapturedFrame(writeFrame, frame); err != nil {
		m.inner.guardedMu.Lock()
		delete(m.inner.guarded.bashActivityWaiters, id)
		m.inner.guardedMu.Unlock()
		return nil, err
	}
	select {
	case result, ok := <-reply:
		if !ok {
			return nil, fmt.Errorf("Kernel bash activity request did not settle")
		}
		var status struct {
			Status string          `json:"status"`
			Reason json.RawMessage `json:"reason"`
		}
		_ = json.Unmarshal(result, &status)
		if status.Status != "ok" {
			var reason *string
			if json.Unmarshal(status.Reason, &reason) != nil || reason == nil {
				return nil, fmt.Errorf("Kernel bash activity failed")
			}
			return nil, fmt.Errorf("%s", *reason)
		}
		return result, nil
	case <-time.After(3 * time.Second):
		m.inner.guardedMu.Lock()
		delete(m.inner.guarded.bashActivityWaiters, id)
		m.inner.guardedMu.Unlock()
		return nil, fmt.Errorf("Kernel bash activity request did not settle")
	}
}
func (m *ReplKernelManager) factoryActivity(action string, runID, specID *string, timeoutMS *uint64) (json.RawMessage, error) {
	if !m.isRunning() {
		return nil, fmt.Errorf("Kernel is not running")
	}
	validAction := false
	for _, candidate := range FACTORY_ACTIVITY_ACTIONS {
		if action == candidate {
			validAction = true
			break
		}
	}
	if !validAction {
		return nil, fmt.Errorf("unknown factory activity action")
	}
	timeout := uint64(0)
	if timeoutMS != nil {
		timeout = *timeoutMS
	}
	if timeout > FACTIVITY_WATCH_TIMEOUT_MS_CAP {
		timeout = FACTIVITY_WATCH_TIMEOUT_MS_CAP
	}
	id := uuid.NewString()
	reply := make(chan json.RawMessage, 1)
	m.inner.guardedMu.Lock()
	if !m.inner.guarded.lifecycle.isRunning() {
		m.inner.guardedMu.Unlock()
		return nil, fmt.Errorf("Kernel is not running")
	}
	m.inner.guarded.factoryActivityWaiters[id] = reply
	writeFrame := m.inner.writeProtocolFrame
	m.inner.guardedMu.Unlock()
	frame, _ := json.Marshal(map[string]any{"type": "factory_activity", "id": id, "action": action, "runId": runID, "specId": specID, "timeoutMs": timeout})
	if err := writeCapturedFrame(writeFrame, frame); err != nil {
		m.inner.guardedMu.Lock()
		delete(m.inner.guarded.factoryActivityWaiters, id)
		m.inner.guardedMu.Unlock()
		return nil, err
	}
	bound := time.Duration(FACTIVITY_SETTLE_TIMEOUT_MS) * time.Millisecond
	if action == "watch" {
		bound += time.Duration(timeout) * time.Millisecond
		bound += time.Duration(FACTIVITY_SETTLE_TIMEOUT_MS) * time.Millisecond
	}
	select {
	case result, ok := <-reply:
		if !ok {
			return nil, fmt.Errorf("Kernel factory activity request did not settle")
		}
		fields := rawObject(result)
		status, ok := kernelRawString(fields, "status")
		if !ok || status != "ok" {
			reason, ok := kernelRawString(fields, "reason")
			if !ok {
				reason = "Kernel factory activity failed"
			}
			return nil, fmt.Errorf("%s", reason)
		}
		value, ok := fields["result"]
		if !ok {
			return nil, fmt.Errorf("Kernel factory activity reply carried no result")
		}
		return value, nil
	case <-time.After(bound):
		m.inner.guardedMu.Lock()
		delete(m.inner.guarded.factoryActivityWaiters, id)
		m.inner.guardedMu.Unlock()
		return nil, fmt.Errorf("Kernel factory activity request did not settle")
	}
}
func (m *ReplKernelManager) listNamespaceNames(signal *AbortSignal) ([]string, bool) {
	if !m.isRunning() {
		return nil, false
	}
	opts := ExecuteOptions{Internal: true, Signal: signal}
	r, err := m.enqueueRequest(Request{Type: "list_names"}, opts, nil)
	if err != nil {
		m.inner.appendDiagnostic("namespace listing error: " + err.Error())
		return nil, false
	}
	return m.namespaceNamesResult(r)
}

func (m *ReplKernelManager) namespaceNamesResult(r InternalExecuteResult) ([]string, bool) {
	if r.result.Status != ExecuteStatusOK {
		m.inner.appendDiagnostic("namespace listing failed: " + DescribeFailure(r.result))
		return nil, false
	}
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(r.doneFields, &obj)
	var values []json.RawMessage
	_ = json.Unmarshal(obj["names"], &values)
	names := []string{}
	for _, value := range values {
		var name string
		if len(value) > 0 && value[0] == '"' && json.Unmarshal(value, &name) == nil {
			names = append(names, name)
		}
	}
	return names, true
}
func (m *ReplKernelManager) mcpToolListing(servers []string, perServerTimeoutMS uint64) []json.RawMessage {
	if !m.isRunning() {
		return nil
	}
	if len(servers) == 0 {
		return []json.RawMessage{}
	}
	id := uuid.NewString()
	reply := make(chan json.RawMessage, 1)
	m.inner.guardedMu.Lock()
	if !m.inner.guarded.lifecycle.isRunning() {
		m.inner.guardedMu.Unlock()
		return nil
	}
	m.inner.guarded.mcpStatusWaiters[id] = reply
	writeFrame := m.inner.writeProtocolFrame
	m.inner.guardedMu.Unlock()
	frame, _ := json.Marshal(map[string]any{"type": "mcp_status", "id": id, "servers": servers, "timeout_ms": perServerTimeoutMS})
	if err := writeCapturedFrame(writeFrame, frame); err != nil {
		m.inner.guardedMu.Lock()
		delete(m.inner.guarded.mcpStatusWaiters, id)
		m.inner.guardedMu.Unlock()
		m.inner.appendDiagnostic("mcp tool listing error: " + err.Error())
		return nil
	}
	select {
	case result, ok := <-reply:
		if !ok {
			m.inner.appendDiagnostic("mcp tool listing did not settle inside the per-server bound")
			return nil
		}
		fields := rawObject(result)
		status, ok := kernelRawString(fields, "status")
		if !ok || status != "ok" {
			if !ok {
				status = "unset status"
			}
			m.inner.appendDiagnostic("mcp tool listing failed: " + status)
			return nil
		}
		var values []json.RawMessage
		if json.Unmarshal(fields["connections"], &values) != nil || values == nil {
			return []json.RawMessage{}
		}
		return values
	case <-time.After(time.Duration(perServerTimeoutMS+1000) * time.Millisecond):
		m.inner.guardedMu.Lock()
		delete(m.inner.guarded.mcpStatusWaiters, id)
		m.inner.guardedMu.Unlock()
		m.inner.appendDiagnostic("mcp tool listing did not settle inside the per-server bound")
		return nil
	}
}

const factoryActivityWatchTimeoutCap uint64 = 60000
