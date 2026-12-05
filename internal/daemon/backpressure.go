package daemon

import "encoding/json"

const (
	WorkerInflightCapacity     = 128
	EventRingCapacity          = 4096
	TargetedEventQueueCapacity = 4096
	ClientOutboundCapacity     = 32 * 1024
	ClientDispatchConcurrency  = 64
)

// Keep outbound buffering larger than a single worker's admitted request bound.
var _ [ClientOutboundCapacity - WorkerInflightCapacity - 1]struct{}

type RouteAdmission uint8

const (
	ClientRequest RouteAdmission = iota
	SupervisorInternal
)

func workerOverloadedResponse(commandType, workerID string) WorkerReply {
	response := responseFailure(nil, commandType, "Session worker "+workerID+" is overloaded; retry later", map[string]any{"code": "worker_overloaded"})
	payload, _ := json.Marshal(response)
	return WorkerReply{Typed: payload}
}
