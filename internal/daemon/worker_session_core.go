package daemon

import (
	"encoding/json"
	"math"
	"time"
)

const ignoredWakeLimit uint32 = 3

type parkedTurnRow struct {
	InputID  string
	InputIDs []string
	Row      json.RawMessage
}

// SessionCore is the worker's mutable session state, protected by the worker lock.
type SessionCore struct {
	ActiveSessionID                                                                     string
	Generation                                                                          string
	LastEventSequence                                                                   uint64
	Store                                                                               *SessionFile
	CWD                                                                                 string
	queues                                                                              sessionQueues
	queueRevision                                                                       uint64
	Busy, Created                                                                       bool
	AbortRequested, TurnCancelled, TurnCompleted, SuppressAbortedRow, ShutdownRequested bool
	Compacting                                                                          bool
	RunningToolCalls                                                                    map[string]struct{}
	ToolUseCount                                                                        uint64
	RunningAdmissionIDs                                                                 map[string]struct{}
	AutoCompactionEnabled                                                               bool
	LastActionSnapshot                                                                  json.RawMessage
	RLMDepth                                                                            uint32
	LastActivityMS                                                                      uint64
	RuntimeKind                                                                         string
	RLMChildID, ParentActiveSessionID, ParentSessionID, ChildScript                     *string
	ServiceTier, ActiveServiceTier                                                      *string
	SteeringMode, FollowUpMode                                                          string
	ForcedAllSteering                                                                   bool
	ScopedModels                                                                        []json.RawMessage
	RetryAbortRequested, QueuedInputSuspended                                           bool
	IgnoredBackgroundWakes                                                              uint32
	// FollowUpPassedOver counts turns that started from steering while follow-ups waited.
	FollowUpPassedOver   uint32
	InboxReadSincePickup bool
	// ReminderWake marks a turn started by a repeat inbox reminder: only reading the inbox answers it.
	ReminderWake          bool
	ToolUsesAtPickup      uint64
	PendingNextTurn       []parkedTurnRow
	ActiveAction          json.RawMessage
	CompactionActiveMS    uint64
	CompactionActiveSince time.Time
	CompactionEpoch       *string
}

func NewSessionCore(activeSessionID string) *SessionCore {
	emptyActionSnapshot := SessionActionSnapshot{
		Steering:  []string{},
		FollowUps: []string{},
	}
	return &SessionCore{
		ActiveSessionID:       activeSessionID,
		Generation:            NewDisplayID(),
		RuntimeKind:           "top-level",
		AutoCompactionEnabled: true,
		SteeringMode:          "all",
		FollowUpMode:          "one-at-a-time",
		LastActionSnapshot:    json.RawMessage(mustJSON(emptyActionSnapshot)),
		RunningToolCalls:      map[string]struct{}{},
		RunningAdmissionIDs:   map[string]struct{}{},
		ScopedModels:          []json.RawMessage{},
		PendingNextTurn:       []parkedTurnRow{},
	}
}

type sessionQueues struct {
	steering, followUp []QueuedItem
}

func (c SessionCore) steeringItems() []QueuedItem { return c.queues.steering }
func (c SessionCore) followUpItems() []QueuedItem { return c.queues.followUp }

func (c *SessionCore) queueItems(lane Lane) []QueuedItem {
	if lane == LaneFollowUp {
		return c.queues.followUp
	}
	return c.queues.steering
}

func (c *SessionCore) setQueue(lane Lane, items []QueuedItem) {
	if lane == LaneFollowUp {
		c.queues.followUp = items
	} else {
		c.queues.steering = items
	}
	c.queueRevision++
}

func (c *SessionCore) mutateQueue(lane Lane, mutate func([]QueuedItem)) {
	mutate(c.queueItems(lane))
	c.queueRevision++
}

func (c *SessionCore) setQueues(steering, followUp []QueuedItem) {
	c.queues.steering, c.queues.followUp = steering, followUp
	c.queueRevision++
}

func (c *SessionCore) Enqueue(lane Lane, item QueuedItem) {
	item = cloneQueuedItem(item)
	if lane == LaneFollowUp {
		c.setQueue(lane, EnqueuePriority(c.followUpItems(), item))
	} else {
		c.setQueue(lane, EnqueuePriority(c.steeringItems(), item))
	}
}
func (c *SessionCore) BackgroundWakesPaused() bool {
	return c.IgnoredBackgroundWakes >= ignoredWakeLimit
}
func (c *SessionCore) HoldsBackgroundWakes() bool {
	if !c.BackgroundWakesPaused() {
		return false
	}
	for _, lane := range [][]QueuedItem{c.steeringItems(), c.followUpItems()} {
		for _, item := range lane {
			if item.Priority != PriorityBackground || item.QueueKey == nil || (*item.QueueKey != InboxArrivalQueueKey && *item.QueueKey != InboxReminderQueueKey) {
				return false
			}
		}
	}
	return true
}
func (c *SessionCore) SettleBackgroundWake(unread int) bool {
	if unread == 0 || c.InboxReadSincePickup || c.AbortRequested || !c.ReminderWake && c.ToolUseCount > c.ToolUsesAtPickup {
		return false
	}
	c.IgnoredBackgroundWakes++
	return c.IgnoredBackgroundWakes == ignoredWakeLimit
}
func (c *SessionCore) HasOngoingWork() bool {
	return c.Busy || c.Compacting || len(c.steeringItems()) > 0 || len(c.followUpItems()) > 0
}
func (c *SessionCore) CompactionClock() (uint64, *uint64) {
	return c.CompactionClockAt(time.Now(), uint64(time.Now().UnixMilli()))
}
func (c *SessionCore) CompactionClockAt(monotonicNow time.Time, wallNowMS uint64) (uint64, *uint64) {
	return compactionClockAt(c.CompactionActiveMS, c.CompactionActiveSince, monotonicNow, wallNowMS)
}

func compactionClockAt(activeMS uint64, activeSince, monotonicNow time.Time, wallNowMS uint64) (uint64, *uint64) {
	if activeSince.IsZero() {
		return activeMS, nil
	}
	return addCompactionElapsed(activeMS, monotonicNow.Sub(activeSince)), &wallNowMS
}
func (c *SessionCore) CompactionEpochID() *string { return c.CompactionEpoch }
func (c *SessionCore) StartCompactionClock()      { c.StartCompactionClockAt(time.Now()) }
func (c *SessionCore) StartCompactionClockAt(now time.Time) {
	if c.CompactionActiveSince.IsZero() {
		c.CompactionActiveSince = now
	}
}
func (c *SessionCore) stopCompactionClockAt(now time.Time) {
	if !c.CompactionActiveSince.IsZero() {
		c.CompactionActiveMS = addCompactionElapsed(c.CompactionActiveMS, now.Sub(c.CompactionActiveSince))
		c.CompactionActiveSince = time.Time{}
	}
}
func (c *SessionCore) SettleCompactionClock() error {
	c.stopCompactionClockAt(time.Now())
	if c.Store != nil {
		_, err := c.Store.PersistCompactionClock(c.CompactionActiveMS, c.CompactionEpoch)
		return err
	}
	return nil
}
func (c *SessionCore) ResetCompactionClock(epoch *string) {
	c.ResetCompactionClockAt(epoch, time.Now())
}
func (c *SessionCore) ResetCompactionClockAt(epoch *string, now time.Time) {
	c.CompactionActiveMS = 0
	if !c.CompactionActiveSince.IsZero() {
		c.CompactionActiveSince = now
	}
	c.CompactionEpoch = epoch
}
func (c *SessionCore) RestoreCompactionClock(activeMS uint64, epoch *string) {
	c.CompactionActiveMS = activeMS
	c.CompactionActiveSince = time.Time{}
	c.CompactionEpoch = epoch
}
func (c *SessionCore) PersistGoalState(goal any) {
	if c.Store == nil {
		return
	}
	data, err := json.Marshal(goal)
	if err == nil {
		fields := map[string]json.RawMessage{
			"customType": mustJSON(GoalStateCustomType),
			"data":       data,
		}
		_, err = c.Store.PersistEntry("custom", fields, "")
	}
	if err != nil {
		println("bh-daemon: goal-state persistence failed:", err.Error())
	}
}
func (c *SessionCore) NextEventSequence() uint64 { c.LastEventSequence++; return c.LastEventSequence }
func (c *SessionCore) SessionEventPayload(event json.RawMessage) ([]byte, error) {
	sequence := c.NextEventSequence()
	meta := CreateDaemonEventMeta(c.ActiveSessionID, sequence, nil, &c.Generation)
	return json.Marshal(map[string]any{"type": "session_event", "activeSessionId": c.ActiveSessionID, "event": event, "meta": meta})
}

// addCompactionElapsed saturates like the persisted Rust clock.
func addCompactionElapsed(activeMS uint64, elapsed time.Duration) uint64 {
	if elapsed <= 0 {
		return activeMS
	}
	ms := uint64(elapsed / time.Millisecond)
	if math.MaxUint64-activeMS < ms {
		return math.MaxUint64
	}
	return activeMS + ms
}
