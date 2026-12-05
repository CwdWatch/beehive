package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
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
	TimeMS   int64  `json:"timeMs"`
	Severity string `json:"severity"`
	Category string `json:"category"`
	Subject  string `json:"subject"`
	Summary  string `json:"summary"`
	Session  string `json:"sessionId"`
}

func ReadIncidentLogEntries(path string) []IncidentLogEntry {
	f, e := os.Open(path)
	if e != nil {
		return nil
	}
	defer f.Close()
	var out []IncidentLogEntry
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 4096), 4*1024*1024)
	for s.Scan() {
		var r IncidentLogEntry
		if json.Unmarshal(s.Bytes(), &r) == nil && r.Summary != "" {
			out = append(out, r)
		}
	}
	return out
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
	var r map[string]any
	if json.Unmarshal([]byte(line), &r) != nil {
		return IncidentLogEntry{}, false
	}
	ts, ok := r["ts"].(string)
	if !ok {
		return IncidentLogEntry{}, false
	}
	msg, ok := r["msg"].(string)
	if !ok {
		return IncidentLogEntry{}, false
	}
	ms, ok := incidentTimestamp(ts)
	if !ok {
		return IncidentLogEntry{}, false
	}
	level, _ := r["level"].(string)
	if level == "" {
		level = "warn"
	}
	component, _ := r["component"].(string)
	if component == "" {
		component = "unknown"
	}
	return IncidentLogEntry{TimeMS: ms, Severity: level, Category: component, Subject: component, Summary: msg}, true
}
func parseIncidentDaemonLine(line string) (IncidentLogEntry, bool) {
	line = strings.TrimSpace(line)
	if len(line) < 4 || line[0] != '[' {
		return IncidentLogEntry{}, false
	}
	i := strings.IndexByte(line, ']')
	if i < 0 {
		return IncidentLogEntry{}, false
	}
	ms, ok := incidentTimestamp(line[1:i])
	if !ok {
		return IncidentLogEntry{}, false
	}
	msg := strings.TrimSpace(line[i+1:])
	if msg == "" {
		return IncidentLogEntry{}, false
	}
	component := "coding-agent.daemon"
	if strings.HasPrefix(msg, "supervisor:") {
		component = "coding-agent.daemon-supervisor"
		msg = strings.TrimSpace(strings.TrimPrefix(msg, "supervisor:"))
	}
	return IncidentLogEntry{TimeMS: ms, Severity: "warn", Category: component, Subject: component, Summary: msg}, true
}
func incidentTimestamp(s string) (int64, bool) {
	layouts := []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"}
	for _, l := range layouts {
		if t, e := time.Parse(l, strings.TrimSpace(s)); e == nil {
			return t.UnixMilli(), true
		}
	}
	return 0, false
}

func IncidentReportText(o IncidentCommandOptions, w IncidentWindow, entries []IncidentLogEntry) string {
	filtered := []IncidentLogEntry{}
	for _, e := range entries {
		if e.TimeMS < w.SinceMS || e.TimeMS > w.UntilMS {
			continue
		}
		if o.Session != "" && !strings.Contains(e.Session, o.Session) && !strings.Contains(e.Subject, o.Session) {
			continue
		}
		filtered = append(filtered, e)
	}
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].TimeMS < filtered[j].TimeMS })
	var b strings.Builder
	fmt.Fprintf(&b, "Incident timeline (%s — %s)\n", FormatIncidentTime(w.SinceMS), FormatIncidentTime(w.UntilMS))
	for _, e := range filtered {
		fmt.Fprintf(&b, "%s  %-8s %-12s %s\n", FormatIncidentTime(e.TimeMS), e.Severity, e.Category, e.Summary)
	}
	if len(filtered) == 0 {
		b.WriteString("No incident events found in this window.\n")
	}
	return strings.TrimRight(b.String(), "\n")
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
	fmt.Println(IncidentReportText(o, w, entries))
	return 0
}
