package daemon

import (
	"os"
	"strconv"
	"strings"
)

const (
	DefaultWorkerConnectTimeoutMS uint64 = 30_000
	WorkerAuthFloorMS             uint64 = 10_000
	WorkerConnectTimeoutEnv              = "PA_DAEMON_WORKER_CONNECT_TIMEOUT_MS"
	WorkerConnectProbeMS          uint64 = 500
	WorkerConnectBackoffMS        uint64 = 1
)

// WorkerConnectTimeout returns a positive millisecond override, or the default.
func WorkerConnectTimeout() uint64 {
	raw, err := strconv.ParseUint(strings.TrimSpace(os.Getenv(WorkerConnectTimeoutEnv)), 10, 64)
	if err != nil || raw == 0 {
		return DefaultWorkerConnectTimeoutMS
	}
	return raw
}
