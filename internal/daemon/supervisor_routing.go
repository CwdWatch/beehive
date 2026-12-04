package daemon

import (
	"os"
	"strconv"
	"strings"
)

const (
	RouteTimeoutMS         uint64 = 30_000
	SummaryTimeoutMS       uint64 = 5_000
	RouteTimeoutEnv               = "BEEHIVE_DAEMON_ROUTE_TIMEOUT_MS"
	WorkerRequestTimeoutMS uint64 = 24 * 60 * 60 * 1000
	WorkerNotConnected            = "Session worker is not connected"
)

// RouteTimeout resolves the positive millisecond environment override.
func RouteTimeout() uint64 {
	raw := strings.TrimSpace(os.Getenv(RouteTimeoutEnv))
	n, err := strconv.ParseUint(raw, 10, 64)
	if err == nil && n > 0 {
		return n
	}
	return RouteTimeoutMS
}

// ClientRouteTimeout gives long-running model operations the worker request budget.
func ClientRouteTimeout(commandType string) uint64 {
	switch commandType {
	case "prompt_and_wait", "wait_for_idle", "wait_for_headless_completion", "compact", "navigate_tree":
		return WorkerRequestTimeoutMS
	default:
		return RouteTimeout()
	}
}
