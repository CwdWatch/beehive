package daemon

import (
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultLostExitMS          uint64 = 5 * 60_000
	FirstSupervisorCheck              = 1500 * time.Millisecond
	SupervisorCheckInterval           = 5 * time.Second
	SupervisorCheckIntervalEnv        = "BEEHIVE_WORKER_SUPERVISOR_CHECK_INTERVAL_MS"
	SupervisorLostExitEnv             = "BEEHIVE_WORKER_SUPERVISOR_LOST_EXIT_MS"
)

// LostExitMS parses the worker orphan-exit override, retaining the default for invalid values.
func LostExitMS(raw string) uint64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return DefaultLostExitMS
	}
	return uint64(value)
}
