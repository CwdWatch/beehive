package types

import (
	"fmt"
	"sort"
	"strings"
)

const (
	stallGapMs          int64 = 600000
	errorBurstThreshold       = 3
	errorBurstWindowMs  int64 = 600000
)

func FormatIncidentDuration(ms int64) string {
	seconds := (ms + 500) / 1000
	if seconds < 1 {
		seconds = 1
	}
	s := seconds % 60
	m := (seconds / 60) % 60
	h := seconds / 3600
	if h > 0 {
		if m > 0 {
			return fmt.Sprintf("%dh%dm", h, m)
		}
		return fmt.Sprintf("%dh", h)
	}
	if m > 0 {
		if s > 0 {
			return fmt.Sprintf("%dm%ds", m, s)
		}
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%ds", s)
}
func densestRun(es []IncidentEvent, w int64) (int, int) {
	bestStart, best, start := 0, 0, 0
	for end := range es {
		for start <= end && es[end].TimeMs-es[start].TimeMs > w {
			start++
		}
		if n := end - start + 1; n > best {
			bestStart, best = start, n
		}
	}
	return bestStart, best
}
func ComputeIncidentAnomalies(events []IncidentEvent) []IncidentEvent {
	groups := map[string][]IncidentEvent{}
	order := []string{}
	for _, e := range events {
		if e.Category == IncidentCategoryAnomaly {
			continue
		}
		if _, ok := groups[e.Subject]; !ok {
			order = append(order, e.Subject)
		}
		groups[e.Subject] = append(groups[e.Subject], e)
	}
	out := []IncidentEvent{}
	for _, subject := range order {
		g := groups[subject]
		sort.SliceStable(g, func(i, j int) bool { return g[i].TimeMs < g[j].TimeMs })
		timeouts := []IncidentEvent{}
		bursts := []IncidentEvent{}
		for _, e := range g {
			if e.EventClass == "timeout" {
				timeouts = append(timeouts, e)
			}
			if e.EventClass == "command-failure" || e.EventClass == "auth" || e.EventClass == "diagnostic" {
				bursts = append(bursts, e)
			}
		}
		if len(timeouts) >= 2 {
			i, n := densestRun(timeouts, TimeoutStallWindowMs)
			if n >= 2 {
				span := timeouts[i+n-1].TimeMs - timeouts[i].TimeMs
				out = append(out, anomalyEvent(timeouts[i].TimeMs, IncidentSeverityError, subject, fmt.Sprintf("%s: %d command timeouts over %s", subject, n, FormatIncidentDuration(span))))
			}
		}
		if len(bursts) >= errorBurstThreshold {
			i, n := densestRun(bursts, errorBurstWindowMs)
			if n >= errorBurstThreshold {
				sev := IncidentSeverityInfo
				for _, e := range bursts[i : i+n] {
					if e.Severity.Rank() > sev.Rank() {
						sev = e.Severity
					}
				}
				span := bursts[i+n-1].TimeMs - bursts[i].TimeMs
				out = append(out, anomalyEvent(bursts[i].TimeMs, sev, subject, fmt.Sprintf("%s: %d warnings/errors over %s", subject, n, FormatIncidentDuration(span))))
			}
		}
		if strings.HasPrefix(subject, "session ") {
			for i := 1; i < len(g); i++ {
				gap := g[i].TimeMs - g[i-1].TimeMs
				if gap >= stallGapMs {
					out = append(out, anomalyEvent(g[i-1].TimeMs, IncidentSeverityWarn, subject, fmt.Sprintf("%s: %s event gap (no logged events)", subject, FormatIncidentDuration(gap))))
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TimeMs < out[j].TimeMs })
	return out
}
func anomalyEvent(ms int64, s IncidentSeverity, subject, summary string) IncidentEvent {
	return IncidentEvent{TimeMs: ms, Severity: s, Category: IncidentCategoryAnomaly, EventClass: "anomaly", Subject: subject, Summary: summary}
}
func LatestIncidentStallTimeoutBySubject(events []IncidentEvent) map[string]int64 {
	g := map[string][]IncidentEvent{}
	for _, e := range events {
		if e.EventClass == "timeout" {
			g[e.Subject] = append(g[e.Subject], e)
		}
	}
	out := map[string]int64{}
	for subject, es := range g {
		sort.SliceStable(es, func(i, j int) bool { return es[i].TimeMs < es[j].TimeMs })
		i, n := densestRun(es, TimeoutStallWindowMs)
		if n >= 2 {
			out[subject] = es[i+n-1].TimeMs
		}
	}
	return out
}
