package daemon

import (
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// RPCState contains the connection-scoped state shared by concurrent command handlers.
type RPCState struct {
	Session       *RPCSession
	Writer        *LineWriter
	CWD           string
	AgentDir      string
	Compacting    atomic.Int64
	AutonomousMu  sync.Mutex
	Autonomous    core.AutonomousRuntimeState
	LastGoalMu    sync.Mutex
	LastGoal      types.GoalState
	QueuePumpMu   sync.Mutex
	PumpSuspended atomic.Bool
	ModelOps      sync.Mutex
	SessionOps    sync.Mutex
}

// RPCCompactionFrame builds the requested-compaction event, omitting optional
// fields when their Rust RPC counterparts would omit them.
func rpcSessionActionsSnapshot(instance *agent.Agent, state agent.AgentStateSnapshot) map[string]any {
	steering := instance.SteeringPreviews()
	followUps := instance.FollowUpPreviews()
	snapshot := map[string]any{"queuedCount": len(steering) + len(followUps), "steering": steering, "followUps": followUps}
	if state.IsStreaming {
		snapshot["active"] = map[string]any{"kind": "turn", "phase": "running"}
	}
	return snapshot
}

func rpcQueueModeWireName(mode agent.QueueMode) (string, bool) {
	switch mode {
	case agent.QueueAll:
		return "all", true
	case agent.QueueOneAtATime:
		return "one-at-a-time", true
	default:
		return "", false
	}
}

func RPCCompactionFrame(kind string, instructions *string, result any) map[string]any {
	frame := map[string]any{"type": kind, "reason": "requested"}
	if kind == "compaction_start" {
		if instructions != nil {
			frame["customInstructions"] = *instructions
		}
		return frame
	}
	if result != nil {
		frame["result"] = result
	}
	frame["aborted"] = false
	frame["willRetry"] = false
	if instructions != nil {
		frame["customInstructions"] = *instructions
	}
	return frame
}
