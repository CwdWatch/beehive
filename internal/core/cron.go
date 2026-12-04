package core

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const DefaultHeartbeatSchedule = "every 5m"

type JobStatus string

const (
	JobStatusActive    JobStatus = "active"
	JobStatusPaused    JobStatus = "paused"
	JobStatusCompleted JobStatus = "completed"
	JobStatusCancelled JobStatus = "cancelled"
)

type ScheduleKind string

const (
	ScheduleKindOnce     ScheduleKind = "once"
	ScheduleKindCron     ScheduleKind = "cron"
	ScheduleKindInterval ScheduleKind = "interval"
)

type DeliveryMode string

const (
	DeliveryModeSteer    DeliveryMode = "steer"
	DeliveryModeFollowUp DeliveryMode = "follow_up"
)

type AgentCronSchedule struct {
	Kind       ScheduleKind `json:"kind"`
	Expression string       `json:"expression"`
	IntervalMs *uint64      `json:"intervalMs,omitempty"`
}
type AgentCronJob struct {
	ID              string            `json:"id"`
	Status          JobStatus         `json:"status"`
	Source          *string           `json:"source,omitempty"`
	RuntimeKind     *string           `json:"runtimeKind,omitempty"`
	DeliveryMode    *DeliveryMode     `json:"deliveryMode,omitempty"`
	ActiveSessionID string            `json:"activeSessionId"`
	SessionID       string            `json:"sessionId"`
	SessionFile     string            `json:"sessionFile"`
	Cwd             string            `json:"cwd"`
	Label           *string           `json:"label,omitempty"`
	Prompt          string            `json:"prompt"`
	Schedule        AgentCronSchedule `json:"schedule"`
	CreatedAt       string            `json:"createdAt"`
	UpdatedAt       string            `json:"updatedAt"`
	NextRunAt       *string           `json:"nextRunAt,omitempty"`
	LastRunAt       *string           `json:"lastRunAt,omitempty"`
	LastSkippedAt   *string           `json:"lastSkippedAt,omitempty"`
	LastError       *string           `json:"lastError,omitempty"`
	RunCount        uint64            `json:"runCount"`
}
type ParsedHeartbeatCommand struct {
	Action, Schedule, Instruction string
	DeliveryMode                  *DeliveryMode
}
type HeartbeatSessionActivity struct {
	IsStreaming, IsCompacting, IsRetrying, IsBashRunning, HasPendingSessionWork bool
	UnfinishedActionCount                                                       int
}

func parseAmountUnit(s string) (uint64, string, bool) {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, "", false
	}
	n, e := strconv.ParseUint(s[:i], 10, 64)
	return n, strings.TrimSpace(s[i:]), e == nil
}
func unitMultiplier(unit string, seconds bool) uint64 {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "m", "min", "mins", "minute", "minutes":
		return 60000
	case "h", "hr", "hrs", "hour", "hours":
		return 3600000
	case "d", "day", "days":
		return 86400000
	case "s", "sec", "secs", "second", "seconds":
		if seconds {
			return 1000
		}
	}
	return 0
}
func ParseAgentCronSchedule(input string, nowMillis uint64) (AgentCronSchedule, uint64, error) {
	text := strings.Trim(strings.TrimSpace(input), "\"'")
	lower := strings.ToLower(text)
	if n, u, ok := parseAmountUnit(strings.TrimPrefix(lower, "in ")); strings.HasPrefix(lower, "in ") && ok && unitMultiplier(u, false) > 0 {
		return AgentCronSchedule{Kind: ScheduleKindOnce, Expression: text}, nowMillis + n*unitMultiplier(u, false), nil
	}
	for _, p := range []string{"every ", "each "} {
		if strings.HasPrefix(lower, p) {
			n, u, ok := parseAmountUnit(strings.TrimPrefix(lower, p))
			m := unitMultiplier(u, true)
			if ok && m > 0 {
				interval := n * m
				if interval < 10000 {
					return AgentCronSchedule{}, 0, fmt.Errorf("Recurring interval must be at least 10 seconds")
				}
				return AgentCronSchedule{Kind: ScheduleKindInterval, Expression: text, IntervalMs: &interval}, nowMillis + interval, nil
			}
		}
	}
	if strings.HasPrefix(lower, "at ") {
		t, e := time.Parse(time.RFC3339, strings.TrimSpace(text[3:]))
		if e != nil {
			return AgentCronSchedule{}, 0, fmt.Errorf("Invalid one-shot schedule. Use: at <ISO date>")
		}
		ms := uint64(t.UnixMilli())
		if ms <= nowMillis {
			return AgentCronSchedule{}, 0, fmt.Errorf("One-shot schedule must be in the future")
		}
		return AgentCronSchedule{Kind: ScheduleKindOnce, Expression: text}, ms, nil
	}
	expression := normalizeCronAlias(text)
	next, err := nextCronRun(expression, nowMillis)
	if err != nil {
		return AgentCronSchedule{}, 0, err
	}
	return AgentCronSchedule{Kind: ScheduleKindCron, Expression: expression}, next, nil
}
func NormalizeHeartbeatSchedule(input *string) string {
	if input == nil || strings.TrimSpace(*input) == "" {
		return DefaultHeartbeatSchedule
	}
	s := strings.TrimSpace(*input)
	if _, u, ok := parseAmountUnit(s); ok && u != "" && unitMultiplier(u, true) > 0 {
		return "every " + s
	}
	return s
}
func NormalizeHeartbeatDeliveryMode(s *string) (*DeliveryMode, error) {
	if s == nil {
		return nil, nil
	}
	if *s == "steer" {
		v := DeliveryModeSteer
		return &v, nil
	}
	if *s == "follow_up" {
		v := DeliveryModeFollowUp
		return &v, nil
	}
	return nil, fmt.Errorf("Heartbeat delivery mode must be \"steer\" or \"follow_up\"")
}
func ResolveHeartbeatStreamingBehavior(m *DeliveryMode) string {
	if m != nil && *m == DeliveryModeFollowUp {
		return "followUp"
	}
	return "steer"
}
func IsHeartbeatCronJob(j AgentCronJob) bool {
	return j.Source != nil && (*j.Source == "heartbeat" || *j.Source == "rlm_heartbeat")
}
func ShouldDeferHeartbeatCronJob(j AgentCronJob, a HeartbeatSessionActivity) bool {
	if !IsHeartbeatCronJob(j) {
		return false
	}
	if a.IsCompacting || a.IsRetrying || a.IsBashRunning || a.HasPendingSessionWork || (!a.IsStreaming && a.UnfinishedActionCount > 0) {
		return true
	}
	return a.IsStreaming && ResolveHeartbeatStreamingBehavior(j.DeliveryMode) == "followUp"
}

func cronFieldMatch(field string, value, min, max int) bool {
	if field == "*" {
		return true
	}
	for _, part := range strings.Split(field, ",") {
		step := 1
		base := part
		if i := strings.IndexByte(part, '/'); i >= 0 {
			base = part[:i]
			n, e := strconv.Atoi(part[i+1:])
			if e != nil || n <= 0 {
				continue
			}
			step = n
		}
		lo, hi := min, max
		if base != "*" {
			if i := strings.IndexByte(base, '-'); i >= 0 {
				var e error
				lo, e = strconv.Atoi(base[:i])
				if e != nil {
					continue
				}
				hi, e = strconv.Atoi(base[i+1:])
				if e != nil {
					continue
				}
			} else {
				var e error
				lo, e = strconv.Atoi(base)
				if e != nil {
					continue
				}
				hi = lo
			}
		}
		for n := lo; n <= hi; n += step {
			if n == value {
				return true
			}
		}
	}
	return false
}
func nextCronRun(expression string, after uint64) (uint64, error) {
	f := strings.Fields(expression)
	if len(f) != 5 {
		return 0, fmt.Errorf("Invalid cron expression: %s", expression)
	}
	t := time.UnixMilli(int64(after)).UTC().Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(1, 0, 0)
	for !t.After(limit) {
		dow := int(t.Weekday())
		dom := cronFieldMatch(f[2], t.Day(), 1, 31)
		weekday := cronFieldMatch(f[4], dow, 0, 7) || dow == 0 && cronFieldMatch(f[4], 7, 0, 7)
		dayMatch := dom && weekday
		if f[2] == "*" {
			dayMatch = weekday
		} else if f[4] == "*" {
			dayMatch = dom
		}
		if cronFieldMatch(f[0], t.Minute(), 0, 59) && cronFieldMatch(f[1], t.Hour(), 0, 23) && dayMatch && cronFieldMatch(f[3], int(t.Month()), 1, 12) {
			return uint64(t.UnixMilli()), nil
		}
		t = t.Add(time.Minute)
	}
	return 0, fmt.Errorf("Cron schedule has no next run")
}

func NextRunAtForSchedule(schedule AgentCronSchedule, after uint64) (*uint64, error) {
	switch schedule.Kind {
	case ScheduleKindOnce:
		return nil, nil
	case ScheduleKindInterval:
		if schedule.IntervalMs == nil || *schedule.IntervalMs == 0 {
			return nil, fmt.Errorf("Invalid interval schedule: %s", schedule.Expression)
		}
		v := after + *schedule.IntervalMs
		return &v, nil
	case ScheduleKindCron:
		v, e := nextCronRun(schedule.Expression, after)
		if e != nil {
			return nil, e
		}
		return &v, nil
	default:
		return nil, fmt.Errorf("Invalid schedule kind")
	}
}
func IsDueJob(job AgentCronJob, now uint64) bool {
	if job.Status != JobStatusActive || job.NextRunAt == nil {
		return false
	}
	t, e := time.Parse(time.RFC3339Nano, *job.NextRunAt)
	return e == nil && uint64(t.UnixMilli()) <= now
}

func ParseHeartbeatCommand(input string) (ParsedHeartbeatCommand, error) {
	text := strings.TrimSpace(input)
	if strings.HasPrefix(text, "/heartbeat") {
		rest := strings.TrimPrefix(text, "/heartbeat")
		if rest == "" || len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t' || rest[0] == '\n') {
			text = strings.TrimSpace(rest)
		}
	}
	switch text {
	case "", "status":
		return ParsedHeartbeatCommand{Action: "status"}, nil
	case "pause":
		return ParsedHeartbeatCommand{Action: "pause"}, nil
	case "resume":
		return ParsedHeartbeatCommand{Action: "resume"}, nil
	case "clear", "stop":
		return ParsedHeartbeatCommand{Action: "clear"}, nil
	}
	delivery := (*DeliveryMode)(nil)
	for _, flag := range []string{"--steer", "--follow-up"} {
		if strings.HasPrefix(text, flag+" ") {
			mode := DeliveryModeSteer
			if flag == "--follow-up" {
				mode = DeliveryModeFollowUp
			}
			delivery = &mode
			text = strings.TrimSpace(strings.TrimPrefix(text, flag+" "))
			break
		}
	}
	schedule := DefaultHeartbeatSchedule
	if strings.HasPrefix(text, "--every ") {
		rest := strings.TrimPrefix(text, "--every ")
		fields := strings.Fields(rest)
		if len(fields) < 2 {
			return ParsedHeartbeatCommand{}, fmt.Errorf("Usage: /heartbeat [--every <interval>] [--steer|--follow-up] <instruction>")
		}
		schedule = NormalizeHeartbeatSchedule(&fields[0])
		text = strings.TrimSpace(strings.TrimPrefix(rest, fields[0]))
	}
	if text == "" {
		return ParsedHeartbeatCommand{}, fmt.Errorf("Usage: /heartbeat [--every <interval>] [--steer|--follow-up] <instruction>")
	}
	return ParsedHeartbeatCommand{Action: "set", Schedule: schedule, Instruction: text, DeliveryMode: delivery}, nil
}
