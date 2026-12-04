package daemon

import (
	"strings"
	"unicode/utf8"
)

// compactActionLabel collapses whitespace and limits an active queue label to 160 runes.
func compactActionLabel(text string) string {
	compact := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(compact) <= 160 {
		return compact
	}
	runes := []rune(compact)
	return strings.TrimRight(string(runes[:157]), " ") + "..."
}

// summaryProjection contains the live values needed to derive summary status fields.
type summaryProjection struct {
	Busy, Compacting, HasQueued, HasRunningSubagents bool
	MessageCount                                     int
	RuntimeKind                                      string
}

// projectSummaryStatus mirrors the shared lifecycle/activity/active decision used by roster rows.
func projectSummaryStatus(p summaryProjection) (lifecycle, activity string, active bool) {
	streaming := p.Busy
	lifecycle = "draft"
	if p.RuntimeKind == "subagent" || p.MessageCount != 0 || streaming {
		lifecycle = "live"
	}
	if streaming || p.Compacting || p.HasRunningSubagents {
		activity = "working"
	} else {
		activity = "idle"
	}
	active = streaming || p.Compacting || p.HasQueued
	return
}

// sessionSnapshot projects the two queue lanes into their stable client-visible text form.
func sessionSnapshot(core *SessionCore) SessionActionSnapshot {
	lane := func(items []QueuedItem) []string {
		rows := make([]string, 0, len(items))
		for _, item := range items {
			if item.Preview != nil {
				rows = append(rows, *item.Preview)
			} else {
				rows = append(rows, item.Message)
			}
		}
		return rows
	}
	return SessionActionSnapshot{
		QueuedCount: uint32(len(core.Steering) + len(core.FollowUp)),
		Steering:    lane(core.Steering), FollowUps: lane(core.FollowUp),
	}
}
