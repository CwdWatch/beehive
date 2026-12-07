package cli

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const sessionsMaxCellWidth = 60

// FormatSessionsTableValues renders the one-line-per-agent `sessions` operator table.
func FormatSessionsTableValues(sessions []map[string]any, nowMS int64) string {
	sorted := append([]map[string]any(nil), sessions...)
	sort.SliceStable(sorted, func(i, j int) bool { return sessionsSortKey(sorted[i]) < sessionsSortKey(sorted[j]) })
	rows := make([][]string, 0, len(sorted))
	for _, s := range sorted {
		name := compactSessionCell(stringAt(s, "sessionName"))
		if name == "" {
			name = FormatSessionDisplayID(stringAt(s, "id"))
		}
		summary, _ := json.Marshal(s)
		activity := types.SessionActivityDetail(summary, types.SessionActivityOptions{HeartbeatLabel: "heartbeat"})
		recap := compactSessionCell(stringAt(s, "summary"))
		if recap != "" {
			if activity != "" {
				activity += " · "
			}
			activity += recap
		}
		status := stringAt(s, "statusLabel")
		if status == "" {
			status = sessionsRosterStatus(s)
		}
		errText := compactSessionCell(stringAt(s, "modelFallbackMessage"))
		if stringAt(s, "statusLabel") == "failed" || stringAt(s, "workerState") == "failed" {
			errText = "worker failed"
		}
		rows = append(rows, []string{truncateSessionCell(name), status, truncateSessionCell(activity), sessionAge(stringAt(s, "lastHeardFromAt"), nowMS), truncateSessionCell(errText), formatUsage(s)})
	}
	return formatSessionTable([]string{"name", "status", "activity", "last heard", "error", "usage"}, rows)
}

func sessionsSortKey(s map[string]any) int {
	label, worker := stringAt(s, "statusLabel"), stringAt(s, "workerState")
	roster := sessionsRosterStatus(s)
	switch {
	case label == "failed" || worker == "failed":
		return 0
	case label == "recovering" || worker == "recovering":
		return 1
	case label == "queued" || roster == "running":
		return 2
	case roster == "idle":
		return 3
	default:
		return 4
	}
}
func sessionsRosterStatus(s map[string]any) string {
	if v := stringAt(s, "rosterStatus"); v != "" {
		return v
	}
	b, _ := json.Marshal(s)
	switch types.ClassifySummaryValue(b, false) {
	case types.AgentRosterStatusRunning:
		return "running"
	case types.AgentRosterStatusIdle:
		return "idle"
	default:
		return "inactive"
	}
}
func compactSessionCell(s string) string {
	s = strings.ReplaceAll(s, "\x1b", "")
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}
func truncateSessionCell(s string) string {
	if displayWidth(s) <= sessionsMaxCellWidth {
		return s
	}
	var b strings.Builder
	width := 0
	for _, r := range s {
		w := 1
		if isWideRune(r) {
			w = 2
		}
		if width+w > sessionsMaxCellWidth-1 {
			break
		}
		b.WriteRune(r)
		width += w
	}
	return b.String() + "…"
}
func sessionAge(s string, nowMS int64) string {
	if s == "" {
		return ""
	}
	ms, ok := ParseISOMs(s)
	if !ok {
		return ""
	}
	delta := nowMS - ms
	if delta < 0 {
		delta = 0
	}
	d := time.Duration(delta) * time.Millisecond
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	days := int(d / (24 * time.Hour))
	if days < 7 {
		return fmt.Sprintf("%dd", days)
	}
	weeks := days / 7
	if weeks < 52 {
		return fmt.Sprintf("%dw", weeks)
	}
	return fmt.Sprintf("%dy", weeks/52)
}
func formatUsage(s map[string]any) string {
	v, present := s["usage"]
	if !present {
		return ""
	}
	u, _ := v.(map[string]any)
	in := numberValue(u["inputTokens"])
	out := numberValue(u["outputTokens"])
	cost, _ := u["cost"].(float64)
	if n, ok := u["cost"].(json.Number); ok {
		if value, err := n.Float64(); err == nil {
			cost = value
		}
	}
	return fmt.Sprintf("%s/%s $%s", formatUsageTokens(in), formatUsageTokens(out), formatSessionFixed(cost, 2))
}
func numberValue(v any) uint64 {
	switch n := v.(type) {
	case json.Number:
		value, err := strconv.ParseUint(string(n), 10, 64)
		if err == nil {
			return value
		}
	case uint64:
		return n
	case int:
		return uint64(max(0, n))
	}
	return 0
}
func formatUsageTokens(n uint64) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	divisor, suffix := float64(1000), "k"
	if n >= 1_000_000_000 {
		divisor, suffix = 1e9, "b"
	} else if n >= 1_000_000 {
		divisor, suffix = 1e6, "m"
	}
	return formatSessionFixed(float64(n)/divisor, 1) + suffix
}

func formatSessionFixed(value float64, digits int) string {
	return new(big.Rat).SetFloat64(math.Abs(value)).FloatString(digits)
}
func sessionRelativeTime(v any, nowMS int64) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	n, ok := ParseISOMs(s)
	if !ok {
		return ""
	}
	d := time.Duration(nowMS-n) * time.Millisecond
	if d < time.Minute {
		return "now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}
