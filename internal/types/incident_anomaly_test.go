package types

import "testing"

func TestIncidentAnomalyDensestClustersAndGaps(t *testing.T) {
	base := int64(1789070400000)
	minute := int64(60000)
	a := "/tmp/beehive-501/daemon.sock"
	b := "/tmp/other/daemon.sock"
	events := []IncidentEvent{{TimeMs: base + 2*minute, EventClass: "timeout", Subject: a}, {TimeMs: base + 8*minute, EventClass: "timeout", Subject: a}, {TimeMs: base + 9*minute, EventClass: "timeout", Subject: a}, {TimeMs: base + 21*minute, EventClass: "timeout", Subject: a}, {TimeMs: base + 3*minute, EventClass: "timeout", Subject: b}, {TimeMs: base + 10*minute, EventClass: "timeout", Subject: b}, {TimeMs: base + 30*minute, EventClass: "timeout", Subject: b}}
	out := ComputeIncidentAnomalies(events)
	summaries := map[string]bool{}
	for _, e := range out {
		summaries[e.Summary] = true
	}
	if !summaries[a+": 4 command timeouts over 19m"] || !summaries[b+": 3 command timeouts over 27m"] {
		t.Fatalf("%#v", out)
	}
	if got := LatestIncidentStallTimeoutBySubject(events)[a]; got != base+21*minute {
		t.Fatalf("latest %d", got)
	}
	session := []IncidentEvent{{TimeMs: base, EventClass: "command-failure", Subject: "session s"}, {TimeMs: base + 5*minute, EventClass: "command-failure", Subject: "session s"}, {TimeMs: base + 30*minute, EventClass: "command-failure", Subject: "session s"}}
	gaps := ComputeIncidentAnomalies(session)
	found := false
	for _, x := range gaps {
		if x.Summary == "session s: 25m event gap (no logged events)" && x.TimeMs == base+5*minute {
			found = true
		}
	}
	if !found {
		t.Fatalf("%#v", gaps)
	}
}
