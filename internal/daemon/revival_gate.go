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
