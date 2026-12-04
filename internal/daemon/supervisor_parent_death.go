package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

const (
	ChildCloseRetryAttempts uint32 = 3
	ChildCloseRetryDelayMS  uint64 = 5_000
)

// ChildNamesParent matches the durable runtimeMetadata parent identity on a descriptor.
func ChildNamesParent(createCommand json.RawMessage, parentID string) bool {
	var command struct {
		RuntimeMetadata json.RawMessage `json:"runtimeMetadata"`
	}
	if json.Unmarshal(createCommand, &command) != nil || len(command.RuntimeMetadata) == 0 {
		return false
	}
	var metadata struct {
		ParentActiveSessionID string `json:"parentActiveSessionId"`
	}
	if json.Unmarshal(command.RuntimeMetadata, &metadata) != nil {
		return false
	}
	return metadata.ParentActiveSessionID != "" && metadata.ParentActiveSessionID == parentID
}

// DeadParentChild is one captured resident child; retries never re-query the registry.
// StopWorker performs the supervisor-side registry, roster, and ledger cleanup after the
// routed kill has established intentional exit.
type DeadParentChild interface {
	WorkerID() string
	KillForParentDeath(context.Context) (bool, error)
	MarkStopRequested()
	StopWorker(context.Context) error
	LogParentDeath(string)
}

// ResidentChildDescriptor is the durable metadata used to select workers spawned by one parent.
type ResidentChildDescriptor struct {
	WorkerID      string
	CreateCommand json.RawMessage
	Child         DeadParentChild
}

// SelectResidentChildren joins only direct durable parentActiveSessionId links. It excludes
// the parent's own worker and never joins from a relaunched parent's reused address later.
func SelectResidentChildren(parentWorkerID, parentActiveSessionID string, residents []ResidentChildDescriptor) []DeadParentChild {
	children := make([]DeadParentChild, 0)
	for _, resident := range residents {
		if resident.WorkerID == parentWorkerID || resident.Child == nil {
			continue
		}
		if ChildNamesParent(resident.CreateCommand, parentActiveSessionID) {
			children = append(children, resident.Child)
		}
	}
	return children
}

// DeadParentCloser performs supervisor-side child cleanup and passive-row reseeding.
type DeadParentCloser interface {
	ChildrenOf(string) []DeadParentChild
	IsShuttingDown() bool
	NoteChildrenClosed(int)
}

// CloseChildrenOfDeadParent kills captured RLM children before parent recovery. It is
// best effort: failures retry asynchronously without joining a relaunched parent's children.
func CloseChildrenOfDeadParent(ctx context.Context, owner DeadParentCloser, parentActiveID string) {
	children := owner.ChildrenOf(parentActiveID)
	if len(children) == 0 {
		return
	}
	pending := make([]DeadParentChild, 0, len(children))
	closed := 0
	for _, child := range children {
		if closeDeadChild(ctx, child) {
			closed++
		} else {
			pending = append(pending, child)
		}
	}
	if closed > 0 {
		owner.NoteChildrenClosed(closed)
	}
	if len(pending) > 0 {
		go retryDeadChildren(ctx, owner, pending)
	}
}

func retryDeadChildren(ctx context.Context, owner DeadParentCloser, children []DeadParentChild) {
	pending := children
	for attempt := uint32(0); attempt < ChildCloseRetryAttempts; attempt++ {
		timer := time.NewTimer(time.Duration(ChildCloseRetryDelayMS) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if owner.IsShuttingDown() {
			return
		}
		next := make([]DeadParentChild, 0, len(pending))
		closed := 0
		for _, child := range pending {
			if closeDeadChild(ctx, child) {
				closed++
			} else {
				next = append(next, child)
			}
		}
		if closed > 0 {
			owner.NoteChildrenClosed(closed)
		}
		pending = next
		if len(pending) == 0 {
			return
		}
	}
	for _, child := range pending {
		child.LogParentDeath("RLM child worker " + child.WorkerID() + " outlived its dead parent and could not be closed")
	}
}

func closeDeadChild(ctx context.Context, child DeadParentChild) bool {
	ok, err := child.KillForParentDeath(ctx)
	if err != nil {
		child.LogParentDeath("parent-death close of RLM child worker " + child.WorkerID() + " failed: " + err.Error())
		return false
	}
	if !ok {
		child.LogParentDeath("parent-death close of RLM child worker " + child.WorkerID() + " failed: worker refused the close")
		return false
	}
	child.MarkStopRequested()
	if err := child.StopWorker(ctx); err != nil {
		child.LogParentDeath("parent-death stop of RLM child worker " + child.WorkerID() + " failed: " + err.Error() + "; the routed kill owns the rest")
	}
	return true
}

// closeChildrenOfDeadParent snapshots direct children from the resident registry before
// any retry can observe a relaunched parent sharing the same active-session address.
func (s *Supervisor) closeChildrenOfDeadParent(ctx context.Context, parent *ResidentWorker) {
	parentID := parent.Descriptor.RootActiveSessionID
	children := make([]*ResidentWorker, 0)
	for _, resident := range s.registry.List() {
		if resident.WorkerID == parent.WorkerID {
			continue
		}
		command, err := readResidentCreateCommand(resident.DescriptorPath)
		if err != nil {
			continue
		}
		if ChildNamesParent(command, parentID) {
			children = append(children, resident)
		}
	}
	if len(children) == 0 {
		return
	}
	s.logLine(fmt.Sprintf("session worker %s died with %d resident RLM child(ren); closing them with the parent", parent.WorkerID, len(children)))
	pending := make([]*ResidentWorker, 0, len(children))
	closed := 0
	for _, child := range children {
		if s.closeDeadChild(ctx, child) {
			closed++
		} else {
			pending = append(pending, child)
		}
	}
	s.noteChildrenClosed(closed)
	if len(pending) > 0 {
		go s.retryCloseChildren(ctx, pending)
	}
}

func readResidentCreateCommand(path string) (json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read resident descriptor: %w", err)
	}
	var descriptor map[string]json.RawMessage
	if err := json.Unmarshal(data, &descriptor); err != nil {
		return nil, fmt.Errorf("decode resident descriptor: %w", err)
	}
	command := descriptor["createCommand"]
	if len(command) == 0 {
		return nil, nil
	}
	return command, nil
}

func (s *Supervisor) retryCloseChildren(ctx context.Context, children []*ResidentWorker) {
	pending := children
	for attempt := uint32(0); attempt < ChildCloseRetryAttempts; attempt++ {
		timer := time.NewTimer(time.Duration(ChildCloseRetryDelayMS) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if s.shuttingDown.Load() {
			return
		}
		next := make([]*ResidentWorker, 0, len(pending))
		closed := 0
		for _, child := range pending {
			if s.closeDeadChild(ctx, child) {
				closed++
			} else {
				next = append(next, child)
			}
		}
		s.noteChildrenClosed(closed)
		pending = next
		if len(pending) == 0 {
			return
		}
	}
	for _, child := range pending {
		s.logLine(fmt.Sprintf("RLM child worker %s outlived its dead parent and could not be closed", child.WorkerID))
	}
}

func (s *Supervisor) closeDeadChild(ctx context.Context, child *ResidentWorker) bool {
	response, err := s.routeCommandTyped(ctx, child, "kill", json.RawMessage(`{"rlmCloseReason":"shutdown"}`), time.Duration(RouteTimeout())*time.Millisecond, SupervisorInternal)
	if err != nil {
		s.logLine(fmt.Sprintf("parent-death close of RLM child worker %s failed: %v", child.WorkerID, err))
		return false
	}
	if !response.Success {
		message := "worker refused the close"
		if response.Error != nil {
			message = *response.Error
		}
		s.logLine(fmt.Sprintf("parent-death close of RLM child worker %s failed: %s", child.WorkerID, message))
		return false
	}
	child.Transition(RequestStop)
	if err := s.stopWorker(ctx, child); err != nil {
		s.logLine(fmt.Sprintf("parent-death stop of RLM child worker %s failed: %v; the routed kill owns the rest", child.WorkerID, err))
	}
	return true
}

// stopWorker applies the normal supervisor-owned durable retirement after a child's routed kill.
func (s *Supervisor) stopWorker(ctx context.Context, resident *ResidentWorker) error {
	operations, ok := any(s).(WorkerStopOperations)
	if !ok {
		return fmt.Errorf("worker stop operations are not installed")
	}
	return StopWorker(ctx, operations, resident)
}
