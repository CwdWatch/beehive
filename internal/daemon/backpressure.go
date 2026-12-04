package daemon

const (
	WorkerInflightCapacity     = 128
	EventRingCapacity          = 4096
	TargetedEventQueueCapacity = 4096
	ClientOutboundCapacity     = 32 * 1024
	ClientDispatchConcurrency  = 64
)

type RouteAdmission uint8

const (
	ClientRequest RouteAdmission = iota
	SupervisorInternal
)
