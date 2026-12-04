package daemon

// WorkerEnd records whether a resident worker remains supervised.
type WorkerEnd uint8

const (
	WorkerLive WorkerEnd = iota
	WorkerStopping
	WorkerStopped
	WorkerGaveUp
)

// WorkerRouteState is the liveness gate for requests to one resident worker.
type WorkerRouteState struct {
	Connected    bool
	SessionReady bool
	End          WorkerEnd
}

func initialWorkerRouteState() WorkerRouteState { return WorkerRouteState{End: WorkerLive} }
func (s WorkerRouteState) retired() bool        { return s.End == WorkerStopped || s.End == WorkerGaveUp }
func (s WorkerRouteState) stopRequested() bool {
	return s.End == WorkerStopping || s.End == WorkerStopped
}

type workerTransition uint8

const (
	connectionInstalled workerTransition = iota
	connectionLost
	sessionReady
	sessionReplaying
	requestStop
	retireStopped
	giveUp
)

func (s *WorkerRouteState) apply(t workerTransition) {
	switch t {
	case connectionInstalled:
		s.Connected = true
	case connectionLost:
		s.Connected = false
	case sessionReady:
		s.SessionReady = true
	case sessionReplaying:
		s.SessionReady = false
	case requestStop:
		if s.End == WorkerLive || s.End == WorkerStopping {
			s.End = WorkerStopping
		} else {
			s.End = WorkerStopped
		}
	case retireStopped:
		s.End = WorkerStopped
	case giveUp:
		if s.End == WorkerLive || s.End == WorkerGaveUp {
			s.End = WorkerGaveUp
		} else {
			s.End = WorkerStopped
		}
	}
}
