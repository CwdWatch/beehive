package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type IncidentUsageError struct{ Message string }

func (e IncidentUsageError) Error() string { return e.Message }
func ParseIncidentTimeBound(value string, nowMS int64, flag string) (int64, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return 0, IncidentUsageError{flag + " requires a time."}
	}
	invalid := func() (int64, error) {
		return 0, IncidentUsageError{fmt.Sprintf("Invalid time for %s: %q. Use \"2026-09-16T20:02\", \"2026-09-16\", or \"20:02\" (today, UTC).", flag, value)}
	}
	if len(raw) == 5 && raw[2] == ':' {
		t, e := time.Parse("15:04", raw)
		if e != nil {
			return invalid()
		}
		now := time.UnixMilli(nowMS).UTC()
		return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC).UnixMilli(), nil
	}
	layouts := []string{"2006-01-02T15:04:05.999Z07:00", "2006-01-02 15:04:05.999Z07:00", "2006-01-02T15:04Z07:00", "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"}
	for _, l := range layouts {
		if t, e := time.Parse(l, raw); e == nil {
			return t.UnixMilli(), nil
		}
	}
	_ = strconv.IntSize
	return invalid()
}
func FormatIncidentTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}
