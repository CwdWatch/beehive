package daemon

import "strings"

// QueueMode is the delivery policy for steering or follow-up input.
type QueueMode string

// queueMode maps the wire/settings spelling accepted by the Rust turn loop.
// Unknown values leave the agent default unchanged.
func queueMode(value string) (QueueMode, bool) {
	switch value {
	case "all":
		return QueueAll, true
	case "one-at-a-time":
		return QueueOneAtATime, true
	default:
		return "", false
	}
}

const (
	QueueOneAtATime QueueMode = "one-at-a-time"
	QueueAll        QueueMode = "all"
	QueueLatest     QueueMode = "latest"
)

// ParseQueueMode returns a supported queue policy, rejecting unknown values.
func ParseQueueMode(value string) (QueueMode, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "one-at-a-time", "":
		return QueueOneAtATime, true
	case "all":
		return QueueAll, true
	case "latest":
		return QueueLatest, true
	default:
		return "", false
	}
}

// TurnLoop tracks the first-run distinction in a multi-turn agent session.
type TurnLoop struct {
	started bool
	turns   uint64
}

// Start returns whether the caller should emit a turn-start event for this iteration.
func (l *TurnLoop) Start() bool { emit := l.started; l.started = true; l.turns++; return emit }

// Turns returns the number of iterations started.
func (l *TurnLoop) Turns() uint64 { return l.turns }
