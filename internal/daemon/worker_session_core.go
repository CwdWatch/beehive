package daemon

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
