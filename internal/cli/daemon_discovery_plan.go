package cli

import "fmt"

type ReapActionKind int

const (
	ReapRemoveFile ReapActionKind = iota
	ReapKill
	ReapShutdown
	ReapSkip
)

type ReapAction struct {
	Kind   ReapActionKind
	Daemon DaemonInfo
	Reason string
}

func PlanReap(ds []DaemonInfo, force bool) []ReapAction {
	counts := map[int]int{}
	for _, d := range ds {
		if d.PID != nil {
			counts[*d.PID]++
		}
	}
	out := make([]ReapAction, 0, len(ds))
	for _, d := range ds {
		a := ReapAction{Daemon: d}
		switch {
		case d.Status == DaemonOrphanFile:
			a.Kind = ReapRemoveFile
		case d.IsDefault:
			a.Kind = ReapSkip
			a.Reason = "default background service"
		case d.Status == DaemonUnreachable:
			if !force || d.PID == nil {
				a.Kind = ReapSkip
				a.Reason = `unreachable; use "beehive shutdown --force" to stop it`
			} else if counts[*d.PID] > 1 {
				a.Kind = ReapSkip
				a.Reason = fmt.Sprintf("unreachable; pid %d also backs another daemon, not killing", *d.PID)
			} else {
				a.Kind = ReapKill
			}
		case d.SessionCount == nil || *d.SessionCount != 0:
			a.Kind = ReapSkip
			n := "unknown"
			if d.SessionCount != nil {
				n = fmt.Sprint(*d.SessionCount)
			}
			a.Reason = "has " + n + " session(s)"
		default:
			a.Kind = ReapShutdown
		}
		out = append(out, a)
	}
	return out
}
