package cli

import (
	"testing"
	"time"
)

func TestParseIncidentTimeBoundAsUTC(t *testing.T) {
	now := time.Date(2026, time.September, 16, 22, 30, 0, 0, time.UTC).UnixMilli()
	want := time.Date(2026, time.September, 16, 20, 2, 39, 764_000_000, time.UTC).UnixMilli()
	for _, input := range []string{"2026-09-16T20:02:39.764Z", "2026-09-16T20:02:39.764", "2026-09-16T22:02:39.764+02:00"} {
		got, err := ParseIncidentTimeBound(input, now, "--since")
		if err != nil || got != want {
			t.Errorf("ParseIncidentTimeBound(%q) = %d, %v; want %d", input, got, err, want)
		}
	}
	bare, err := ParseIncidentTimeBound("20:02", now, "--since")
	if err != nil || bare != time.Date(2026, time.September, 16, 20, 2, 0, 0, time.UTC).UnixMilli() {
		t.Errorf("bare time = %d, %v", bare, err)
	}
	date, err := ParseIncidentTimeBound("2026-09-16", now, "--since")
	if err != nil || date != time.Date(2026, time.September, 16, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Errorf("date = %d, %v", date, err)
	}
}

func TestParseIncidentTimeBoundRejectsInvalidInput(t *testing.T) {
	now := time.Date(2026, time.September, 16, 22, 30, 0, 0, time.UTC).UnixMilli()
	for _, input := range []string{"2026-02-31", "2026-09-16T25:00", "2026-09-16T20:02+00:60", "2026-09-16T20:02+24:00", "yesterday", ""} {
		if _, err := ParseIncidentTimeBound(input, now, "--until"); err == nil {
			t.Errorf("accepted invalid bound %q", input)
		}
	}
	_, err := ParseIncidentTimeBound("", now, "--until")
	if err == nil || err.Error() != "--until requires a time." {
		t.Fatalf("empty bound error = %v", err)
	}
}

func TestFormatIncidentTime(t *testing.T) {
	ms := time.Date(2026, time.September, 10, 20, 2, 30, 0, time.UTC).UnixMilli()
	if got := FormatIncidentTime(ms); got != "09-10 20:02:30" {
		t.Fatalf("FormatIncidentTime() = %q", got)
	}
}
