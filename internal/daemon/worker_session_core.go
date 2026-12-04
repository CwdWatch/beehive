package daemon

import "time"

const ignoredWakeLimit = 3

type SessionCore struct {
	ActiveSessionID        string
	Steering               []QueuedItem
	FollowUp               []QueuedItem
	Busy                   bool
	Compacting             bool
	IgnoredBackgroundWakes uint32
	InboxReadSincePickup   bool
	AbortRequested         bool
	ToolUseCount           uint64
	ToolUsesAtPickup       uint64
	SteeringMode           string
	FollowUpMode           string
	ForcedAllSteering      bool
	TurnCancelled          bool
	TurnCompleted          bool
	CompactionActiveMS     uint64
	CompactionActiveSince  time.Time
	CompactionEpoch        *string
}

func NewSessionCore(activeSessionID string) *SessionCore {
	return &SessionCore{ActiveSessionID: activeSessionID, SteeringMode: "all", FollowUpMode: "one-at-a-time"}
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
	active := c.CompactionActiveMS
	var since *uint64
	if !c.CompactionActiveSince.IsZero() {
		active += uint64(time.Since(c.CompactionActiveSince).Milliseconds())
		now := uint64(time.Now().UnixMilli())
		since = &now
	}
	return active, since
}
func (c *SessionCore) CompactionEpochID() *string { return c.CompactionEpoch }
func (c *SessionCore) StartCompactionClock() {
	if c.CompactionActiveSince.IsZero() {
		c.CompactionActiveSince = time.Now()
	}
}
func (c *SessionCore) SettleCompactionClock() {
	if !c.CompactionActiveSince.IsZero() {
		elapsed := time.Since(c.CompactionActiveSince).Milliseconds()
		if elapsed > 0 {
			c.CompactionActiveMS += uint64(elapsed)
		}
		c.CompactionActiveSince = time.Time{}
	}
}
func (c *SessionCore) ResetCompactionClock(epoch *string) {
	c.CompactionActiveMS = 0
	if !c.CompactionActiveSince.IsZero() {
		c.CompactionActiveSince = time.Now()
	}
	c.CompactionEpoch = epoch
}
func (c *SessionCore) RestoreCompactionClock(activeMS uint64, epoch *string) {
	c.CompactionActiveMS = activeMS
	c.CompactionActiveSince = time.Time{}
	c.CompactionEpoch = epoch
}
