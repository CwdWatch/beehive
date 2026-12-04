package daemon

type RetirementIntent struct {
	Kind       string
	WasRunning bool
}
type FinishStep uint8

const (
	FinishPending FinishStep = iota
	FinishRosterEmitted
	FinishNotified
	FinishFinished
)

type RetirementEvent struct {
	Kind   string
	Intent RetirementIntent
	Step   FinishStep
}
type retirementPhase uint8

const (
	retirementLive retirementPhase = iota
	retirementDeleting
	retirementClosing
	retirementConfirmed
)

// Retirement tracks child teardown and once-only finish steps.
type Retirement struct {
	phase  retirementPhase
	intent RetirementIntent
	step   FinishStep
}

func LiveRetirement() Retirement { return Retirement{phase: retirementLive} }

// Apply performs a valid retirement transition exactly once.
func (r *Retirement) Apply(e RetirementEvent) bool {
	switch e.Kind {
	case "begin_delete":
		if r.phase != retirementLive {
			return false
		}
		r.phase = retirementDeleting
		return true
	case "begin_close":
		if r.phase != retirementLive && r.phase != retirementDeleting {
			return false
		}
		r.phase = retirementClosing
		return true
	case "kill_refused":
		if r.phase != retirementDeleting {
			return false
		}
		r.phase = retirementLive
		return true
	case "kill_confirmed":
		if r.phase != retirementLive && r.phase != retirementDeleting && r.phase != retirementClosing {
			return false
		}
		r.phase = retirementConfirmed
		r.intent = e.Intent
		r.step = FinishPending
		return true
	case "claim":
		if r.phase != retirementConfirmed || e.Step <= r.step {
			return false
		}
		r.step = e.Step
		return true
	default:
		return false
	}
}
func (r Retirement) ClosedByParent() bool {
	return r.phase == retirementClosing || r.phase == retirementConfirmed
}
func (r Retirement) Retiring() bool {
	return r.phase == retirementDeleting || (r.phase == retirementConfirmed && r.intent.Kind == "delete" && r.intent.WasRunning)
}
func (r Retirement) Intent() (RetirementIntent, bool) {
	return r.intent, r.phase == retirementConfirmed
}
func (r Retirement) Finished() bool {
	return r.phase == retirementConfirmed && r.step == FinishFinished
}
