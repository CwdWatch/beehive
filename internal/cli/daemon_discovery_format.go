package cli

import (
	"fmt"
	"os"
	"strings"
)

type DaemonStatus string

const (
	DaemonCurrent     DaemonStatus = "current"
	DaemonStale       DaemonStatus = "stale"
	DaemonUnreachable DaemonStatus = "unreachable"
	DaemonOrphanFile  DaemonStatus = "orphan-file"
)

type DaemonInfo struct {
	SocketPath        string       `json:"socketPath"`
	PID               *int         `json:"pid,omitempty"`
	UptimeSeconds     *uint64      `json:"uptimeSeconds,omitempty"`
	Version           string       `json:"version,omitempty"`
	ProtocolVersion   *uint64      `json:"protocolVersion,omitempty"`
	SchemaID          string       `json:"schemaId,omitempty"`
	BuildID           string       `json:"buildId,omitempty"`
	ExecutablePath    string       `json:"executablePath,omitempty"`
	PidSource         *PidSource   `json:"pidSource,omitempty"`
	SessionCount      *int         `json:"sessionCount,omitempty"`
	Status            DaemonStatus `json:"status"`
	IsDefault         bool         `json:"isDefault"`
	HasTrackedWorkers *bool        `json:"hasTrackedWorkers,omitempty"`
}

func FormatUptime(s *uint64) string {
	if s == nil {
		return ""
	}
	n := *s
	switch {
	case n < 60:
		return fmt.Sprintf("%ds", n)
	case n < 3600:
		return fmt.Sprintf("%dm", n/60)
	case n < 86400:
		return fmt.Sprintf("%dh", n/3600)
	case n < 604800:
		return fmt.Sprintf("%dd", n/86400)
	default:
		return fmt.Sprintf("%dw", n/604800)
	}
}
func paintCLI(code, s string) string {
	if _, set := os.LookupEnv("NO_COLOR"); set || !isTerminal(os.Stdout) {
		return s
	}
	reset := "39"
	if code == "2" {
		reset = "22"
	}
	return "\x1b[" + code + "m" + s + "\x1b[" + reset + "m"
}
func FormatDaemonListTable(ds []DaemonInfo) string {
	headers := []string{"socket", "pid", "version", "status", "sessions", "uptime"}
	rows := make([][]string, len(ds))
	widths := []int{6, 3, 7, 7, 8, 6}
	for i, d := range ds {
		sock := d.SocketPath
		if d.IsDefault {
			sock += " *"
		}
		pid, session := "", ""
		if d.PID != nil {
			pid = fmt.Sprint(*d.PID)
		}
		if d.SessionCount != nil {
			session = fmt.Sprint(*d.SessionCount)
		}
		status := string(d.Status)
		code := "32"
		if d.Status == DaemonStale {
			code = "33"
		}
		if d.Status == DaemonUnreachable {
			code = "31"
		}
		if d.Status == DaemonOrphanFile {
			code = "2"
		}
		status = paintCLI(code, status)
		rows[i] = []string{sock, pid, d.Version, status, session, FormatUptime(d.UptimeSeconds)}
		for j, x := range rows[i] {
			visible := len([]rune(x))
			if visible > widths[j] {
				widths[j] = visible
			}
		}
	}
	lines := []string{}
	for i, h := range headers {
		lines = append(lines, fmt.Sprintf("%-*s", widths[i], h))
	}
	out := []string{strings.Join(lines, "  ")}
	for _, r := range rows {
		cells := make([]string, len(r))
		for i, x := range r {
			cells[i] = fmt.Sprintf("%-*s", widths[i], x)
		}
		out = append(out, strings.Join(cells, "  "))
	}
	result := strings.Join(out, "\n")
	for _, d := range ds {
		if d.IsDefault {
			return result + "\n\n" + paintCLI("2", "* default background service")
		}
	}
	return result
}
