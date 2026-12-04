package daemon

// RunVerdict describes a child's terminal result.
type RunVerdict struct {
	Kind string
	Text *string
}

// RunEvent is one event in the child's run lifecycle.
type RunEvent struct {
	Kind           string
	FinalTurnError *string
	Error          string
	Reason         *string
}
type runPhase uint8

const (
	phaseRunning runPhase = iota
	phaseVerdict
	phaseSettled
)

// RunState is the authoritative child run lifecycle state.
type RunState struct {
	phase  runPhase
	result RunVerdict
}

func RunningRunState() RunState { return RunState{phase: phaseRunning} }
func ReseededRunState(verdict RunVerdict) RunState {
	return RunState{phase: phaseSettled, result: verdict}
}
func DeletedByParentVerdict() RunVerdict {
	reason := "Deleted by parent orchestrator"
	return RunVerdict{Kind: "cancelled", Text: &reason}
}

// Apply updates the state for an admissible event and reports whether it changed.
func (s *RunState) Apply(event RunEvent) bool {
	switch event.Kind {
	case "idle_read":
		if s.phase != phaseRunning {
			return false
		}
		if event.FinalTurnError != nil {
			s.result = RunVerdict{Kind: "error", Text: event.FinalTurnError}
		} else {
			s.result = RunVerdict{Kind: "done"}
		}
		s.phase = phaseVerdict
		return true
	case "failed":
		if s.phase != phaseRunning {
			return false
		}
		text := event.Error
		s.result = RunVerdict{Kind: "error", Text: &text}
		s.phase = phaseVerdict
		return true
	case "cancel":
		if s.phase != phaseRunning {
			return false
		}
		s.result = RunVerdict{Kind: "cancelled", Text: event.Reason}
		s.phase = phaseVerdict
		return true
	case "cancel_refused":
		if s.phase != phaseVerdict || s.result.Kind != "cancelled" {
			return false
		}
		s.phase = phaseRunning
		s.result = RunVerdict{}
		return true
	case "delete_cancel":
		s.result = DeletedByParentVerdict()
		if s.phase != phaseSettled {
			s.phase = phaseVerdict
		}
		return true
	case "funnel":
		if s.phase != phaseVerdict {
			return false
		}
		s.phase = phaseSettled
		return true
	default:
		return false
	}
}
func (s RunState) Status() string {
	if s.phase == phaseRunning {
		return "running"
	}
	return s.result.Kind
}
func (s RunState) IsRunning() bool             { return s.phase == phaseRunning }
func (s RunState) Verdict() (RunVerdict, bool) { return s.result, s.phase != phaseRunning }
func (s RunState) FunnelFired() bool           { return s.phase == phaseSettled }
func (s RunState) Error() *string {
	if s.result.Kind == "error" || s.result.Kind == "cancelled" {
		return s.result.Text
	}
	return nil
}
