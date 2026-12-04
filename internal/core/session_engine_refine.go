package core

const (
	RefinementAuditCustomType   = "beehive.refinement"
	RefinementOutcomeCustomType = "refinement_outcome"
	RefinementNoticeCustomType  = "refinement_notice"
	AutoRefineCompactReason     = "compact"
)

// AutoRefineGates controls automatic refinement admission.
type AutoRefineGates struct {
	Enabled      bool
	TurnInterval uint64
	Compact      bool
	CooldownMS   uint64
}

func DefaultAutoRefineGates() AutoRefineGates {
	return AutoRefineGates{Enabled: true, TurnInterval: 25, Compact: true, CooldownMS: 1200000}
}
func NewAutoRefineGates(enabled *bool, interval *uint64, compact *bool, cooldownMS *uint64) AutoRefineGates {
	g := DefaultAutoRefineGates()
	if enabled != nil {
		g.Enabled = *enabled
	}
	if interval != nil {
		g.TurnInterval = *interval
		if g.TurnInterval < 1 {
			g.TurnInterval = 1
		}
	}
	if compact != nil {
		g.Compact = *compact
	}
	if cooldownMS != nil {
		g.CooldownMS = *cooldownMS
	}
	return g
}

// RefinementSource identifies the trigger that initiated a refinement.
type RefinementSource uint8

const (
	RefinementAuto RefinementSource = iota
	RefinementUser
	RefinementSelf
)

func (s RefinementSource) String() string {
	switch s {
	case RefinementAuto:
		return "auto"
	case RefinementUser:
		return "user"
	case RefinementSelf:
		return "self"
	}
	return ""
}
