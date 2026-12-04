package daemon

import (
	"strings"
	"sync"
)

// DaemonEventCounts aggregates low-volume event kinds for periodic telemetry summaries.
type DaemonEventCounts struct {
	mu                        sync.Mutex
	counts                    map[string]uint64
	savedSessionsUsageRowsMax uint64
}

// Count records a daemon event using the telemetry schema's count keys.
func (c *DaemonEventCounts) Count(kind, exitReason string) {
	key := kind + "_count"
	if kind == "worker_exited" {
		if exitReason == "normal" {
			key = "worker_exited_normal_count"
		} else {
			key = "worker_exited_crash_count"
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counts == nil {
		c.counts = make(map[string]uint64)
	}
	c.counts[key]++
}

// NoteSavedSessionsListed counts a listing and tracks the usage-row high-water mark.
func (c *DaemonEventCounts) NoteSavedSessionsListed(rows uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counts == nil {
		c.counts = make(map[string]uint64)
	}
	c.counts["saved_sessions_list_count"]++
	if rows > c.savedSessionsUsageRowsMax {
		c.savedSessionsUsageRowsMax = rows
	}
}

// Snapshot returns a detached view of counts and the high-water mark.
func (c *DaemonEventCounts) Snapshot() (map[string]uint64, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	counts := make(map[string]uint64, len(c.counts))
	for kind, count := range c.counts {
		counts[kind] = count
	}
	return counts, c.savedSessionsUsageRowsMax
}

// CleanLogLine strips line endings so a message cannot forge adjacent log records.
func CleanLogLine(message string) string {
	return strings.NewReplacer("\n", " ", "\r", " ").Replace(message)
}
