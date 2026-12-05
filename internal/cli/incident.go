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
	entries := ReadIncidentLogEntries(path)
	fmt.Println(IncidentReportText(o, w, entries))
	return 0
}
