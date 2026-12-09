package core

import (
	"testing"
	"time"
)

const cronBase uint64 = 1_700_000_000_000

func TestCronMatchesEitherRestrictedDayField(t *testing.T) {
	start := uint64(time.Date(2026, time.December, 2, 0, 0, 0, 0, time.UTC).UnixMilli())
	got, err := nextCronRunAfter("0 0 1 * 1", start)
	want := uint64(time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC).UnixMilli())
	if err != nil || got != want {
		t.Fatalf("next run = %v, %v; want %v", time.UnixMilli(int64(got)), err, time.UnixMilli(int64(want)))
	}
}

func TestCronScheduleParsingAndEvaluation(t *testing.T) {
	s, next, err := ParseAgentCronSchedule("IN 2H", cronBase)
	if err != nil || s.Kind != ScheduleKindOnce || next != cronBase+7_200_000 {
		t.Fatalf("parse in schedule: %#v %d %v", s, next, err)
	}
	s, next, err = ParseAgentCronSchedule("each 30s", cronBase)
	if err != nil || s.Kind != ScheduleKindInterval || s.IntervalMs == nil || *s.IntervalMs != 30_000 || next != cronBase+30_000 {
		t.Fatalf("parse interval: %#v %d %v", s, next, err)
	}
	if _, _, err = ParseAgentCronSchedule("every 5s", cronBase); err == nil {
		t.Fatal("expected recurring floor error")
	}
	s, next, err = ParseAgentCronSchedule("@hourly", cronBase)
	if err != nil || s.Expression != "0 * * * *" {
		t.Fatalf("alias: %#v %d %v", s, next, err)
	}
	minute, hour, _, _, _ := civilTime(next)
	if minute != 0 || hour != 23 {
		t.Fatalf("hourly next is %d:%02d", hour, minute)
	}
	for _, bad := range []string{"* * * *", "60 * * * *", "a * * * *", "*/0 * * * *"} {
		if _, _, err = ParseAgentCronSchedule(bad, cronBase); err == nil {
			t.Errorf("accepted invalid cron expression %q", bad)
		}
	}
}
func TestScheduleTimestampAndHeartbeatNormalizationParity(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  uint64
	}{
		{"2030-01-01T01:30:00+01:30", 1_893_456_000_000},
		{"2030-01-01T00:00:00Z", 1_893_456_000_000},
		{"2030-02-30T00:00:00Z", 1_898_640_000_000},
	} {
		got, ok := parseISOMillis(tc.input)
		if !ok || got != tc.want {
			t.Errorf("parseISOMillis(%q) = %d, %t; want %d", tc.input, got, ok, tc.want)
		}
	}
	input := "10M"
	if got := NormalizeHeartbeatSchedule(&input); got != input {
		t.Errorf("NormalizeHeartbeatSchedule(%q) = %q", input, got)
	}
}

func TestHeartbeatCommandOptions(t *testing.T) {
	tests := []struct {
		input, schedule, instruction string
		mode                         *DeliveryMode
	}{{"/heartbeat check build", DefaultHeartbeatSchedule, "check build", nil}, {`/heartbeat --every="15 m" watch things`, "every 15 m", "watch things", nil}, {"/heartbeat every 2h sweep logs", "every 2h", "sweep logs", nil}, {"/heartbeat --deliver follow_up --every 5m ping", "every 5m", "ping", ptrMode(DeliveryModeFollowUp)}, {"/heartbeat --every 5m ping --follow-up", "every 5m", "ping", ptrMode(DeliveryModeFollowUp)}}
	for _, tc := range tests {
		got, err := ParseHeartbeatCommand(tc.input)
		if err != nil || got.Action != "set" || got.Schedule != tc.schedule || got.Instruction != tc.instruction {
			t.Errorf("%q => %#v (%v)", tc.input, got, err)
			continue
		}
		if (got.DeliveryMode == nil) != (tc.mode == nil) || got.DeliveryMode != nil && *got.DeliveryMode != *tc.mode {
			t.Errorf("%q delivery mode = %v", tc.input, got.DeliveryMode)
		}
	}
	if _, err := ParseHeartbeatCommand("/heartbeat --every 10m"); err == nil {
		t.Fatal("expected missing-instruction error")
	}
}
func TestHeartbeatEveryOptionRejectsExtraWhitespace(t *testing.T) {
	_, err := ParseHeartbeatCommand("/heartbeat --every  5m check")
	const want = "Usage: /heartbeat [--every <interval>] [--steer|--follow-up] <instruction>"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func ptrMode(m DeliveryMode) *DeliveryMode { return &m }
func TestDueCronJobFormatting(t *testing.T) {
	job := AgentCronJob{ID: "job1", Status: JobStatusActive, Label: ptrString("sweep"), NextRunAt: ptrString("2000-01-01T00:00:00Z"), Schedule: AgentCronSchedule{Kind: ScheduleKindInterval, Expression: "every 5m"}, RunCount: 3, Prompt: "keep   working", LastError: ptrString("boom")}
	if !IsDueJob(job, 946_684_800_001) || IsDueJob(job, 946_684_799_999) {
		t.Fatal("due check mismatch")
	}
	job.Status = JobStatusPaused
	if IsDueJob(job, 946_684_800_001) {
		t.Fatal("paused job is due")
	}
	job.Status = JobStatusActive
	s := formatAgentCronJob(job)
	if s != `job1 active label="sweep" next=2000-01-01T00:00:00Z last=- runs=3 schedule="every 5m" prompt="keep working" error=boom` {
		t.Fatalf("format = %q", s)
	}
}
func ptrString(s string) *string { return &s }
