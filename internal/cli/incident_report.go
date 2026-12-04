package cli

import (
	"fmt"
	"sort"
	"strings"
)

type IncidentReportOptions struct {
	SinceMS, UntilMS int64
	Session          string
}

func BuildIncidentReport(entries []IncidentLogEntry, o IncidentReportOptions) string {
	filtered := []IncidentLogEntry{}
	for _, e := range entries {
		if e.TimeMS < o.SinceMS || e.TimeMS > o.UntilMS {
			continue
		}
		if o.Session != "" && !strings.Contains(e.Session, o.Session) && !strings.Contains(e.Subject, o.Session) {
			continue
		}
		filtered = append(filtered, e)
	}
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].TimeMS < filtered[j].TimeMS })
	var b strings.Builder
	for _, e := range filtered {
		fmt.Fprintf(&b, "%s %-8s %s: %s\n", FormatIncidentTime(e.TimeMS), e.Severity, e.Subject, e.Summary)
	}
	return strings.TrimRight(b.String(), "\n")
}
