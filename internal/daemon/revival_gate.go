package daemon

import (
	"fmt"
	"time"
)

const RevivalBusyEvidenceMaxAgeMS uint64 = 30 * 60 * 1000
const RevivalClockSkewMS uint64 = 60 * 1000

type RevivalVetoKind uint8

const (
	RevivalGaveUp RevivalVetoKind = iota
	RevivalSessionArchived
	RevivalLiveLeaseHeld
	RevivalStaleBusyEvidence
)

type RevivalVeto struct {
	Kind       RevivalVetoKind
	PID        uint32
	RecordedAt string
}

func (v RevivalVeto) LogReason() string {
	switch v.Kind {
	case RevivalGaveUp:
		return "was failed at the last give-up; not revived (reopens on the next client open)"
	case RevivalSessionArchived:
		return "its session is archived (stopped); not revived (reopens on the next client open)"
	case RevivalLiveLeaseHeld:
		return fmt.Sprintf("a live worker (pid %d) holds its session lease; not revived (one owning daemon)", v.PID)
	case RevivalStaleBusyEvidence:
		return fmt.Sprintf("its busy evidence is stale (recorded %s); not revived (reopens on the next client open)", v.RecordedAt)
	}
	return ""
}

// RevivalEvidenceFresh applies the age and future-clock bounds to an RFC3339 timestamp.
func RevivalEvidenceFresh(recorded time.Time, now time.Time) bool {
	delta := recorded.Sub(now).Milliseconds()
	if delta > int64(RevivalClockSkewMS) {
		return false
	}
	age := now.Sub(recorded).Milliseconds()
	return age <= int64(RevivalBusyEvidenceMaxAgeMS)
}

// RevivalInput is the boot-time evidence used to decide if a worker descriptor can be relaunched.
type RevivalInput struct {
	Lifecycle       string
	SessionArchived bool
	LiveLeasePID    uint32
	BusyRecordedAt  *time.Time
	Now             time.Time
}

// CheckRevival applies the durable vetoes in order; missing/stale busy evidence is not proof of interrupted work.
func CheckRevival(in RevivalInput) *RevivalVeto {
	if in.Lifecycle == "failed" {
		return &RevivalVeto{Kind: RevivalGaveUp}
	}
	if in.SessionArchived {
		return &RevivalVeto{Kind: RevivalSessionArchived}
	}
	if in.LiveLeasePID != 0 {
		return &RevivalVeto{Kind: RevivalLiveLeaseHeld, PID: in.LiveLeasePID}
	}
	if in.BusyRecordedAt == nil || !RevivalEvidenceFresh(*in.BusyRecordedAt, in.Now) {
		recorded := "unknown"
		if in.BusyRecordedAt != nil {
			recorded = in.BusyRecordedAt.UTC().Format(time.RFC3339Nano)
		}
		return &RevivalVeto{Kind: RevivalStaleBusyEvidence, RecordedAt: recorded}
	}
	return nil
}
