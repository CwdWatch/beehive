package daemon

import "os"

// Worker launch timing constants mirror the supervisor's connect and auth budget.
const (
	DefaultWorkerConnectTimeoutMS uint64 = 30_000
	WorkerAuthFloorMS             uint64 = 10_000
	WorkerConnectTimeoutEnv              = "PA_DAEMON_WORKER_CONNECT_TIMEOUT_MS"
	WorkerConnectProbeMS          uint64 = 500
	WorkerConnectBackoffMS        uint64 = 1
)

// SupervisorOptions configures the daemon socket and agent data directory.
type SupervisorOptions struct {
	SocketPath string
	AgentDir   string
}

// WorkerConnectTimeout returns a positive millisecond override, or the default.
func WorkerConnectTimeout() uint64 {
	raw, ok := os.LookupEnv(WorkerConnectTimeoutEnv)
	if !ok {
		return DefaultWorkerConnectTimeoutMS
	}
	var n uint64
	for _, r := range raw {
		if r < '0' || r > '9' {
			return DefaultWorkerConnectTimeoutMS
		}
		n = n*10 + uint64(r-'0')
	}
	if n == 0 {
		return DefaultWorkerConnectTimeoutMS
	}
	return n
}
