package daemon

import (
	"context"
	"encoding/json"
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
