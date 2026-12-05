package cli

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

type IncidentCommandOptions struct{ Since, Until, Session string }
type IncidentWindow struct{ SinceMS, UntilMS int64 }

func ParseIncidentOptions(args []string) (IncidentCommandOptions, error) {
	var o IncidentCommandOptions
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, has := strings.Cut(a, "=")
		if name != "--since" && name != "--until" && name != "--session" {
			return o, IncidentUsageError{fmt.Sprintf("Unknown option for incident: %s", a)}
		}
		if !has {
			if i+1 >= len(args) {
				return o, IncidentUsageError{fmt.Sprintf("Option %s requires a value.", name)}
			}
			i++
			val = args[i]
		}
		if strings.TrimSpace(val) == "" {
			return o, IncidentUsageError{fmt.Sprintf("Option %s requires a value.", name)}
		}
		switch name {
		case "--since":
			o.Since = val
		case "--until":
			o.Until = val
		case "--session":
			o.Session = val
		}
	}
	return o, nil
}
func ResolveIncidentWindow(o IncidentCommandOptions, now int64) (IncidentWindow, error) {
	w := IncidentWindow{now - 86400000, now}
	var e error
	if o.Since != "" {
		w.SinceMS, e = ParseIncidentTimeBound(o.Since, now, "--since")
		if e != nil {
			return w, e
		}
	}
	if o.Until != "" {
		w.UntilMS, e = ParseIncidentTimeBound(o.Until, now, "--until")
		if e != nil {
			return w, e
		}
	}
	if w.SinceMS >= w.UntilMS {
		return w, IncidentUsageError{"--since must be before --until."}
	}
	return w, nil
}

type IncidentLogEntry struct {
	TimeMS   int64                   `json:"timeMs"`
	Severity string                  `json:"severity"`
	Category string                  `json:"category"`
	Subject  string                  `json:"subject"`
	Summary  string                  `json:"summary"`
	Session  string                  `json:"sessionId"`
	Raw      *types.IncidentLogEntry `json:"-"`
}

func ReadIncidentLogEntries(path string) []IncidentLogEntry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var entries []IncidentLogEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 4*1024*1024)
	for scanner.Scan() {
		if entry, ok := parseIncidentJSONLine(scanner.Text()); ok {
			entries = append(entries, entry)
		}
	}
	return entries
}

type incidentLogSource struct {
	Entries          []IncidentLogEntry
	Scanned, Skipped int
	Source           string
}

func readIncidentLogEntries() incidentLogSource {
	dir := filepath.Join(GetAgentDir(), "logs")
	live := filepath.Join(dir, "agent.jsonl")
	paths := []string{live + ".old", live}
	structured := scanIncidentFiles(paths, false)
	if len(structured.Entries) > 0 {
		return structured
	}
	names, err := os.ReadDir(dir)
	if err != nil {
		return structured
	}
	var newest string
	var newestTime time.Time
	for _, ent := range names {
		name := ent.Name()
		if !isIncidentDaemonLog(name) {
			continue
		}
		info, err := ent.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if newest == "" || info.ModTime().After(newestTime) {
			newest = filepath.Join(dir, name)
			newestTime = info.ModTime()
		}
	}
	if newest == "" {
		return structured
	}
	fallback := scanIncidentFiles([]string{newest}, true)
	if len(fallback.Entries) > 0 {
		return fallback
	}
	return structured
}
func isIncidentDaemonLog(name string) bool {
	if !strings.HasSuffix(name, ".log") {
		return false
	}
	stem := strings.TrimSuffix(name, ".log")
	i := strings.LastIndexByte(stem, '.')
	if i < 0 || len(stem)-i != 9 {
		return false
	}
	for _, c := range stem[i+1:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
func scanIncidentFiles(paths []string, daemon bool) incidentLogSource {
	out := incidentLogSource{}
	used := []string{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		used = append(used, path)
		for _, line := range strings.Split(strings.ToValidUTF8(string(data), "�"), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			out.Scanned++
			var e IncidentLogEntry
			ok := false
			if daemon {
				e, ok = parseIncidentDaemonLine(line)
			} else {
				e, ok = parseIncidentJSONLine(line)
			}
			if ok {
				out.Entries = append(out.Entries, e)
			} else {
				out.Skipped++
			}
		}
	}
	out.Source = strings.Join(used, ", ")
	return out
}
func parseIncidentJSONLine(line string) (IncidentLogEntry, bool) {
	entry := types.ParseIncidentLogLine(line)
	if entry == nil {
		return IncidentLogEntry{}, false
	}
	return incidentLogEntryFromTypes(entry), true
}
func parseIncidentDaemonLine(line string) (IncidentLogEntry, bool) {
	entry := types.ParseIncidentDaemonLogLine(line)
	if entry == nil {
		return IncidentLogEntry{}, false
	}
	return incidentLogEntryFromTypes(entry), true
}
func incidentLogEntryFromTypes(entry *types.IncidentLogEntry) IncidentLogEntry {
	return IncidentLogEntry{TimeMS: entry.TimeMs, Severity: entry.Level, Category: entry.Component, Subject: entry.Component, Summary: entry.Msg, Raw: entry}
}
func IncidentReportText(options IncidentCommandOptions, window IncidentWindow, entries []IncidentLogEntry) string {
	return BuildIncidentReport(entries, IncidentReportOptions{SinceMS: window.SinceMS, UntilMS: window.UntilMS, Session: options.Session})
}
func timeNowMS() int64 { return time.Now().UnixMilli() }
func RunIncident(args []string) int {
	o, e := ParseIncidentOptions(args)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 2
	}
	now := timeNowMS()
	w, e := ResolveIncidentWindow(o, now)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 2
	}
	path := filepath.Join(GetAgentDir(), "logs", "agent.jsonl")
	source := readIncidentLogEntries()
	entries := source.Entries
	if len(entries) == 0 && source.Scanned == 0 {
		fmt.Printf("No daemon logs found under %s.\n", filepath.Dir(path))
		return 0
	}
	fmt.Println(BuildIncidentReport(entries, IncidentReportOptions{SinceMS: w.SinceMS, UntilMS: w.UntilMS, Session: o.Session, Source: &source.Source, ScannedCount: &source.Scanned, SkippedCount: &source.Skipped}))
	return 0
}
