package daemon

import (
	"encoding/json"
	"math"
	"time"
)

const ignoredWakeLimit uint32 = 3

// SessionCore is the worker's mutable session state, protected by the worker lock.
type SessionCore struct {
	ActiveSessionID                                                                     string
	Generation                                                                          string
	LastEventSequence                                                                   uint64
	Store                                                                               *SessionFile
	CWD                                                                                 string
	Steering                                                                            []QueuedItem
	FollowUp                                                                            []QueuedItem
	Busy, Created                                                                       bool
	AttachedClientIDs                                                                   []string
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
	InboxReadSincePickup                                                                bool
	ToolUsesAtPickup                                                                    uint64
	PendingNextTurn                                                                     []json.RawMessage
	ActiveAction                                                                        json.RawMessage
	CompactionActiveMS                                                                  uint64
	CompactionActiveSince                                                               time.Time
	CompactionEpoch                                                                     *string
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
		PendingNextTurn:       []json.RawMessage{},
	}
}
func (c *SessionCore) Enqueue(lane Lane, item QueuedItem) {
	item = cloneQueuedItem(item)
	if lane == LaneFollowUp {
		c.FollowUp = EnqueuePriority(c.FollowUp, item)
	} else {
		c.Steering = EnqueuePriority(c.Steering, item)
	}
}
func (c *SessionCore) BackgroundWakesPaused() bool {
	return c.IgnoredBackgroundWakes >= ignoredWakeLimit
}
func (c *SessionCore) HoldsBackgroundWakes() bool {
	if !c.BackgroundWakesPaused() {
		return false
	}
	for _, item := range c.Steering {
		if item.Priority != PriorityBackground {
			return false
		}
	}
	for _, item := range c.FollowUp {
		if item.Priority != PriorityBackground {
			return false
		}
	}
	return true
}
func (c *SessionCore) SettleBackgroundWake(unread int) bool {
	if unread == 0 || c.InboxReadSincePickup || c.AbortRequested || c.ToolUseCount > c.ToolUsesAtPickup {
		return false
	}
	c.IgnoredBackgroundWakes++
	return c.IgnoredBackgroundWakes == ignoredWakeLimit
}
func (c *SessionCore) HasOngoingWork() bool {
	return c.Busy || c.Compacting || len(c.Steering) > 0 || len(c.FollowUp) > 0
}
func (c *SessionCore) CompactionClock() (uint64, *uint64) {
	return c.CompactionClockAt(time.Now(), uint64(time.Now().UnixMilli()))
}
func (c *SessionCore) CompactionClockAt(monotonicNow time.Time, wallNowMS uint64) (uint64, *uint64) {
	if c.CompactionActiveSince.IsZero() {
		return c.CompactionActiveMS, nil
	}
	elapsed := monotonicNow.Sub(c.CompactionActiveSince)
	if elapsed < 0 {
		elapsed = 0
	}
	return c.CompactionActiveMS + uint64(elapsed/time.Millisecond), &wallNowMS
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
		elapsed := now.Sub(c.CompactionActiveSince)
		if elapsed > 0 {
			c.CompactionActiveMS += uint64(elapsed / time.Millisecond)
		}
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
	fields := map[string]json.RawMessage{}
	custom, err := json.Marshal(map[string]any{"customType": "goal_state", "data": goal})
	if err == nil {
		fields["customType"] = json.RawMessage(`"goal_state"`)
		fields["data"] = json.RawMessage(custom)
		_, err = c.Store.PersistEntry("custom", fields, "")
	}
	if err != nil {
		println("bh-daemon: goal-state persistence failed:", err.Error())
	}
}
func (c *SessionCore) NextEventSequence() uint64 { c.LastEventSequence++; return c.LastEventSequence }
func (c *SessionCore) SessionEventPayload(event json.RawMessage) ([]byte, error) {
	sequence := c.NextEventSequence()
	meta := map[string]any{"activeSessionId": c.ActiveSessionID, "sequence": sequence, "generation": c.Generation}
	return json.Marshal(map[string]any{"type": "session_event", "activeSessionId": c.ActiveSessionID, "event": event, "meta": meta})
}

// Saturating duration conversion mirrors Rust's Duration::as_millis and saturating addition.
func durationMillis(d time.Duration) uint64 {
	if d <= 0 {
		return 0
	}
	n := uint64(d / time.Millisecond)
	if n > math.MaxUint64 {
		return math.MaxUint64
	}
	return n
}
