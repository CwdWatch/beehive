package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// senderParentEdgeIs checks durable and active parent identities for a sender.
func senderParentEdgeIs(sender json.RawMessage, ownSessionID *string, ownActiveSessionID string, ownSessionFile string) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(sender, &fields) != nil {
		return false
	}
	read := func(key string) string {
		var value string
		_ = json.Unmarshal(fields[key], &value)
		return value
	}
	if parent := read("parentSessionId"); parent != "" && ownSessionID != nil && *ownSessionID == parent {
		return true
	}
	if parent := read("parentActiveSessionId"); parent != "" && parent == ownActiveSessionID {
		return true
	}
	if parent := read("parentSessionPath"); parent != "" && ownSessionFile != "" {
		a, errA := filepath.Abs(parent)
		b, errB := filepath.Abs(ownSessionFile)
		if errA == nil && errB == nil && filepath.Clean(a) == filepath.Clean(b) {
			return true
		}
	}
	return false
}

func isGoalContextItem(item QueuedItem) bool {
	var row struct {
		CustomType string `json:"customType"`
	}
	return json.Unmarshal(item.CustomMessage, &row) == nil && row.CustomType == core.GoalContextCustomType
}

func isInboxNoticeCustomType(message json.RawMessage) bool {
	var row struct {
		CustomType string `json:"customType"`
	}
	return json.Unmarshal(message, &row) == nil && row.CustomType == types.InboxNoticeCustomType
}

func isInboxNoticeItem(item QueuedItem) bool { return isInboxNoticeCustomType(item.CustomMessage) }

func inboxNoticeIntakeError() string {
	return "Invalid customMessage: the " + types.InboxNoticeCustomType + " custom type is reserved for daemon-authored agent-inbox notices"
}

func isInjectedPromptItem(item QueuedItem) bool {
	return item.Policy == TurnInjected && !item.QueueVisible && !isInboxNoticeItem(item) && !IsReservedChildStatusJSON(item.CustomMessage)
}

// Worker is the process-local owner of session state, event delivery, and queued turns.
type Worker struct {
	Config WorkerConfig
	Core   *SessionCore
	Mu     sync.Mutex
	Events *EventPump
	Work   chan struct{}
	Engine SessionEngine
	cancel context.CancelFunc
}

func NewWorker(config WorkerConfig, engine SessionEngine) *Worker {
	w := &Worker{Config: config, Core: NewSessionCore(config.ActiveSessionID), Events: NewEventPump(), Work: make(chan struct{}, 1), Engine: engine}
	return w
}

// Start owns one serial turn loop until ctx is cancelled.
func (w *Worker) Start(ctx context.Context) error {
	if w == nil || w.Core == nil {
		return fmt.Errorf("worker core is unavailable")
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	runner := &TurnRunner{Core: w.Core, Mu: &w.Mu, Work: w.Work, Execute: func(ctx context.Context, lane Lane, batch []QueuedItem) TurnSettle {
		if w.Engine == nil {
			return TurnSettle{Kind: TurnFailed, Text: "session engine is unavailable"}
		}
		if len(batch) == 0 {
			return TurnSettle{Kind: TurnCompleted}
		}
		err := w.Engine.RunPrompt(ctx, promptRequest(batch[0], batch, lane), func(event EngineEvent) bool {
			if payload, marshalErr := json.Marshal(event); marshalErr == nil {
				w.Events.Send(SessionEventFrame(payload))
			}
			return ctx.Err() == nil
		})
		if err != nil {
			return TurnSettle{Kind: TurnFailed, Text: err.Error()}
		}
		return TurnSettle{Kind: TurnCompleted}
	}}
	go runner.Run(runCtx)
	return nil
}

func (w *Worker) Stop() {
	if w.cancel != nil {
		w.cancel()
	}
}

// Enqueue admits a queued prompt and wakes the serial runner.
func (w *Worker) Enqueue(lane Lane, item QueuedItem) error {
	if w == nil || w.Core == nil {
		return fmt.Errorf("worker core is unavailable")
	}
	w.Mu.Lock()
	w.Core.Enqueue(lane, item)
	w.Mu.Unlock()
	select {
	case w.Work <- struct{}{}:
	default:
	}
	return nil
}

func (w *Worker) Snapshot() SessionCore {
	w.Mu.Lock()
	defer w.Mu.Unlock()
	if w.Core == nil {
		return SessionCore{}
	}
	copy := *w.Core
	copy.Steering = append([]QueuedItem(nil), w.Core.Steering...)
	copy.FollowUp = append([]QueuedItem(nil), w.Core.FollowUp...)
	return copy
}
