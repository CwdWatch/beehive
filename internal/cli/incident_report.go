package cli

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

type IncidentReportOptions struct {
	SinceMS, UntilMS int64
	Session          string
	Source           *string
	ScannedCount     *int
	SkippedCount     *int
}

type aggregatedIncidentEvent struct {
	first, last    types.IncidentEvent
	count, arrival int
}

func colorizeIncidentSeverity(severity types.IncidentSeverity, label string) string {
	code := "2"
	switch severity {
	case types.IncidentSeverityCritical, types.IncidentSeverityError:
		code = "31"
	case types.IncidentSeverityWarn:
		code = "33"
	case types.IncidentSeverityInfo:
		code = "2"
	}
	return incidentPaint(code, label)
}

func aggregateIncidentEvents(events []types.IncidentEvent) []aggregatedIncidentEvent {
	groups := make(map[string]aggregatedIncidentEvent, len(events))
	for arrival, event := range events {
		key := event.Category.AsStr() + "|" + event.Subject + "|" + event.Summary
		group, ok := groups[key]
		if !ok {
			groups[key] = aggregatedIncidentEvent{first: event, last: event, count: 1, arrival: arrival + 1}
			continue
		}
		group.count++
		if event.TimeMs > group.last.TimeMs {
			group.last = event
		}
		if event.TimeMs < group.first.TimeMs {
			group.first = event
		}
		groups[key] = group
	}
	out := make([]aggregatedIncidentEvent, 0, len(groups))
	for _, group := range groups {
		out = append(out, group)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].first.TimeMs != out[j].first.TimeMs {
			return out[i].first.TimeMs < out[j].first.TimeMs
		}
		return out[i].arrival < out[j].arrival
	})
	return out
}

func incidentSessionMatches(event types.IncidentEvent, session string) bool {
	for _, token := range event.Tokens {
		if token != "" && (strings.HasPrefix(token, session) || strings.HasPrefix(session, token)) {
			return true
		}
	}
	return false
}

// BuildIncidentReport classifies and aggregates matching daemon events into a timeline.
func BuildIncidentReport(entries []IncidentLogEntry, options IncidentReportOptions) string {
	rawEntries := make([]types.IncidentLogEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Raw != nil {
			rawEntries = append(rawEntries, *entry.Raw)
			continue
		}
		rawEntries = append(rawEntries, types.IncidentLogEntry{TimeMs: entry.TimeMS, Level: entry.Severity, Component: entry.Category, Msg: entry.Summary, Fields: types.NewOrderedObject()})
	}
	workerPIDs := types.CollectWorkerPidMap(rawEntries)
	allEvents := types.CollectIncidentEvents(rawEntries, workerPIDs)
	events := make([]types.IncidentEvent, 0, len(allEvents))
	for _, event := range allEvents {
		if event.TimeMs >= options.SinceMS && event.TimeMs <= options.UntilMS {
			events = append(events, event)
		}
	}
	filteredSession := ""
	if options.Session != "" {
		matching := make([]types.IncidentEvent, 0, len(events))
		for _, event := range events {
			if incidentSessionMatches(event, options.Session) {
				matching = append(matching, event)
			}
		}
		if len(matching) == 0 && len(events) > 0 {
			return fmt.Sprintf("No daemon events between %s and %s UTC reference session %q.", FormatIncidentTime(options.SinceMS), FormatIncidentTime(options.UntilMS), options.Session)
		}
		events = matching
		filteredSession = options.Session
	}
	reportable := make([]types.IncidentEvent, 0, len(events))
	for _, event := range events {
		if event.Category != types.IncidentCategoryAnomaly {
			reportable = append(reportable, event)
		}
	}
	timelineEvents := append([]types.IncidentEvent(nil), events...)
	timelineEvents = append(timelineEvents, types.ComputeIncidentAnomalies(reportable)...)
	sectionSpecs := []struct {
		title    string
		category types.IncidentCategory
	}{{"Supervisor events", types.IncidentCategorySupervisor}, {"Session anomalies", types.IncidentCategoryAnomaly}, {"Recovery", types.IncidentCategoryRecovery}}
	sections := make([][]string, 0, len(sectionSpecs))
	for _, section := range sectionSpecs {
		sectionEvents := make([]types.IncidentEvent, 0)
		for _, event := range timelineEvents {
			if event.Category == section.category {
				sectionEvents = append(sectionEvents, event)
			}
		}
		groups := aggregateIncidentEvents(sectionEvents)
		lines := make([]string, 0, len(groups)+1)
		for _, group := range groups {
			suffix := ""
			if group.count > 1 {
				suffix = fmt.Sprintf(" (x%d, until %s)", group.count, FormatIncidentTime(group.last.TimeMs))
			}
			severity := fmt.Sprintf("%-8s", group.first.Severity.AsStr())
			lines = append(lines, fmt.Sprintf("  %s  %s  %s%s", FormatIncidentTime(group.first.TimeMs), colorizeIncidentSeverity(group.first.Severity, severity), group.first.Summary, suffix))
		}
		if len(lines) == 0 {
			lines = append(lines, "  "+incidentPaint("2", "(none)"))
		}
		sections = append(sections, append([]string{section.title}, lines...))
	}
	header := []string{"Beehive incident timeline", fmt.Sprintf("Window: %s → %s UTC (%s)", FormatIncidentTime(options.SinceMS), FormatIncidentTime(options.UntilMS), types.FormatIncidentDuration(options.UntilMS-options.SinceMS))}
	if options.Source != nil {
		inWindow := 0
		for _, event := range allEvents {
			if event.TimeMs >= options.SinceMS && event.TimeMs <= options.UntilMS {
				inWindow++
			}
		}
		scanned := len(entries)
		if options.ScannedCount != nil {
			scanned = *options.ScannedCount
		}
		skipped := 0
		if options.SkippedCount != nil {
			skipped = *options.SkippedCount
		}
		skippedText := ""
		if skipped > 0 {
			skippedText = fmt.Sprintf(", %d unreadable skipped", skipped)
		}
		header = append(header, fmt.Sprintf("Source: %s (%d lines scanned, %d events in window%s)", *options.Source, scanned, inWindow, skippedText))
	}
	if filteredSession != "" {
		header = append(header, "Session filter: "+filteredSession)
	}
	lines := append(header, "")
	for _, section := range sections {
		lines = append(lines, section...)
		lines = append(lines, "")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), " \t\n\r")
}

func incidentPaint(code, text string) string {
	if os.Getenv("NO_COLOR") != "" {
		return text
	}
	info, err := os.Stdout.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func IncidentReportText(options IncidentCommandOptions, window IncidentWindow, entries []IncidentLogEntry) string {
	return BuildIncidentReport(entries, IncidentReportOptions{SinceMS: window.SinceMS, UntilMS: window.UntilMS, Session: options.Session})
}
