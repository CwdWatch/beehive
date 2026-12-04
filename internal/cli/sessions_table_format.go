package cli

import (
	"fmt"
	"strings"
	"time"
)

func FormatSessionsTableValues(sessions []map[string]any, nowMS int64) string {
	headers := []string{"ID", "STATUS", "MODEL", "MESSAGES", "UPDATED", "NAME"}
	rows := make([][]string, 0, len(sessions))
	width := []int{len(headers[0]), len(headers[1]), len(headers[2]), len(headers[3]), len(headers[4]), len(headers[5])}
	for _, s := range sessions {
		row := []string{FormatSessionDisplayID(stringAt(s, "sessionId")), stringAt(s, "activity"), stringAt(s, "model.id"), fmt.Sprint(s["messageCount"]), sessionRelativeTime(s["modified"], nowMS), stringAt(s, "sessionName")}
		for i, x := range row {
			if len(x) > width[i] {
				width[i] = len(x)
			}
		}
		rows = append(rows, row)
	}
	line := func(r []string) string {
		c := make([]string, len(r))
		for i, x := range r {
			c[i] = fmt.Sprintf("%-*s", width[i], x)
		}
		return strings.Join(c, "  ")
	}
	out := []string{line(headers)}
	for _, r := range rows {
		out = append(out, line(r))
	}
	return strings.Join(out, "\n")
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
