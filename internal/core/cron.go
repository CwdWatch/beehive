package core

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const DefaultHeartbeatSchedule = "every 5m"
const DefaultHeartbeatDeliveryMode DeliveryMode = DeliveryModeSteer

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
	switch strings.TrimSpace(unit) {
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
	text := stripCronQuotes(strings.TrimSpace(input))
	if text == "" {
		return AgentCronSchedule{}, 0, fmt.Errorf("Cron schedule cannot be empty")
	}
	lower := strings.ToLower(text)
	if rest, ok := strings.CutPrefix(lower, "in "); ok {
		if next, valid := parseInDelay(rest, nowMillis); valid {
			return AgentCronSchedule{Kind: ScheduleKindOnce, Expression: text}, next, nil
		}
	}
	for _, prefix := range []string{"every ", "each "} {
		if rest, ok := strings.CutPrefix(lower, prefix); ok {
			next, valid, err := parseEveryDelay(rest, nowMillis)
			if err != nil {
				return AgentCronSchedule{}, 0, err
			}
			if valid {
				interval := next - nowMillis
				return AgentCronSchedule{Kind: ScheduleKindInterval, Expression: text, IntervalMs: &interval}, next, nil
			}
		}
	}
	if rest, ok := strings.CutPrefix(lower, "at "); ok {
		_ = rest
		when, valid := parseISOMillis(strings.TrimSpace(text[3:]))
		if !valid {
			return AgentCronSchedule{}, 0, fmt.Errorf("Invalid one-shot schedule. Use: at <ISO date>")
		}
		if when <= nowMillis {
			return AgentCronSchedule{}, 0, fmt.Errorf("One-shot schedule must be in the future")
		}
		return AgentCronSchedule{Kind: ScheduleKindOnce, Expression: text}, when, nil
	}
	expression := normalizeCronAlias(text)
	next, err := nextCronRunAfter(expression, nowMillis)
	if err != nil {
		return AgentCronSchedule{}, 0, err
	}
	return AgentCronSchedule{Kind: ScheduleKindCron, Expression: expression}, next, nil
}

const minRecurringIntervalEnv = "BEEHIVE_MIN_RECURRING_INTERVAL_MS"
const oneSecondMs uint64 = 1000
const oneMinuteMs uint64 = 60 * oneSecondMs

func minRecurringIntervalMs() uint64 {
	if raw := os.Getenv(minRecurringIntervalEnv); raw != "" {
		if n, e := strconv.ParseUint(strings.TrimSpace(raw), 10, 64); e == nil && n > 0 {
			return n
		}
	}
	return 10 * oneSecondMs
}
func parseInDelay(rest string, now uint64) (uint64, bool) {
	amount, unit, ok := splitAmountUnit(rest)
	if !ok {
		return 0, false
	}
	mul := unitMultiplier(unit, false)
	if mul == 0 {
		return 0, false
	}
	return saturatingAdd(now, saturatingMultiply(amount, mul)), true
}
func parseEveryDelay(rest string, now uint64) (uint64, bool, error) {
	amount, unit, ok := splitAmountUnit(rest)
	if !ok {
		return 0, false, nil
	}
	mul := unitMultiplier(unit, true)
	if mul == 0 {
		return 0, false, nil
	}
	interval := saturatingMultiply(amount, mul)
	if interval < minRecurringIntervalMs() {
		return 0, false, fmt.Errorf("Recurring interval must be at least 10 seconds")
	}
	return saturatingAdd(now, interval), true, nil
}
func splitAmountUnit(rest string) (uint64, string, bool) {
	s := strings.TrimSpace(rest)
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, "", false
	}
	n, e := strconv.ParseUint(s[:i], 10, 64)
	if e != nil {
		return 0, "", false
	}
	tail := s[i:]
	unit := strings.TrimSpace(tail)
	if unit != "" && !unicode.IsSpace(rune(tail[0])) {
		for _, c := range unit {
			if !unicode.IsLetter(c) {
				return 0, "", false
			}
		}
	}
	return n, unit, true
}
func saturatingMultiply(a, b uint64) uint64 {
	if b != 0 && a > ^uint64(0)/b {
		return ^uint64(0)
	}
	return a * b
}
func saturatingAdd(a, b uint64) uint64 {
	if a > ^uint64(0)-b {
		return ^uint64(0)
	}
	return a + b
}
func stripCronQuotes(s string) string {
	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		return s[1 : len(s)-1]
	}
	return s
}

func NormalizeHeartbeatSchedule(input *string) string {
	if input == nil || strings.TrimSpace(*input) == "" {
		return DefaultHeartbeatSchedule
	}
	text := strings.TrimSpace(*input)
	if _, unit, ok := splitAmountUnit(text); ok && unit != "" && unitMultiplier(unit, true) > 0 {
		return "every " + text
	}
	return text
}
func NormalizeHeartbeatDeliveryMode(s *string) (*DeliveryMode, error) {
	if s == nil {
		return nil, nil
	}
	switch *s {
	case "steer":
		v := DeliveryModeSteer
		return &v, nil
	case "follow_up":
		v := DeliveryModeFollowUp
		return &v, nil
	default:
		return nil, fmt.Errorf("Heartbeat delivery mode must be \"steer\" or \"follow_up\"")
	}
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

type cronFields struct {
	minute, hour, dayOfMonth, month, dayOfWeek map[uint32]struct{}
	dayOfMonthWildcard, dayOfWeekWildcard      bool
}

func nextCronRunAfter(expression string, after uint64) (uint64, error) {
	fields, err := parseCronExpression(expression)
	if err != nil {
		return 0, err
	}
	candidate := (after/oneMinuteMs + 1) * oneMinuteMs
	deadline := candidate + 366*24*60*oneMinuteMs
	for candidate <= deadline {
		t := time.UnixMilli(int64(candidate)).UTC()
		weekday := uint32(t.Weekday())
		dayWeekMatch := containsCron(fields.dayOfWeek, weekday) || (weekday == 0 && containsCron(fields.dayOfWeek, 7))
		dayMonthMatch := containsCron(fields.dayOfMonth, uint32(t.Day()))
		dayMatches := dayMonthMatch && dayWeekMatch
		if !fields.dayOfMonthWildcard && !fields.dayOfWeekWildcard {
			dayMatches = dayMonthMatch || dayWeekMatch
		}
		if containsCron(fields.minute, uint32(t.Minute())) && containsCron(fields.hour, uint32(t.Hour())) && containsCron(fields.month, uint32(t.Month())) && dayMatches {
			return candidate, nil
		}
		candidate += oneMinuteMs
	}
	return 0, fmt.Errorf("Cron schedule did not match within one year: %s", expression)
}
func containsCron(field map[uint32]struct{}, value uint32) bool { _, ok := field[value]; return ok }
func parseCronExpression(expression string) (cronFields, error) {
	parts := strings.Fields(expression)
	if len(parts) != 5 {
		return cronFields{}, fmt.Errorf("Unsupported cron schedule. Use 'in 10m', 'at <ISO date>', @hourly, or five fields: minute hour day month weekday")
	}
	ranges := [5][2]uint32{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	parsed := [5]map[uint32]struct{}{}
	for i, p := range parts {
		v, err := parseCronField(p, ranges[i][0], ranges[i][1])
		if err != nil {
			return cronFields{}, err
		}
		parsed[i] = v
	}
	return cronFields{minute: parsed[0], hour: parsed[1], dayOfMonth: parsed[2], month: parsed[3], dayOfWeek: parsed[4], dayOfMonthWildcard: strings.HasPrefix(parts[2], "*"), dayOfWeekWildcard: strings.HasPrefix(parts[4], "*")}, nil
}
func parseCronField(field string, min, max uint32) (map[uint32]struct{}, error) {
	values := map[uint32]struct{}{}
	for _, part := range strings.Split(field, ",") {
		if part == "" {
			return nil, fmt.Errorf("Invalid cron field: %s", field)
		}
		rangeText, stepText, hasStep := strings.Cut(part, "/")
		step := uint32(1)
		if hasStep {
			n, err := parseCronNumber(stepText, 1, max)
			if err != nil {
				return nil, err
			}
			step = n
		}
		start, end := min, max
		if rangeText != "*" {
			if a, b, hasRange := strings.Cut(rangeText, "-"); hasRange {
				var err error
				start, err = parseCronNumber(a, min, max)
				if err != nil {
					return nil, err
				}
				end, err = parseCronNumber(b, min, max)
				if err != nil {
					return nil, err
				}
				if start > end {
					return nil, fmt.Errorf("Invalid cron range: %s", rangeText)
				}
			} else {
				n, err := parseCronNumber(rangeText, min, max)
				if err != nil {
					return nil, err
				}
				start, end = n, n
			}
		}
		for n := start; n <= end; {
			values[n] = struct{}{}
			if end-n < step {
				break
			}
			n += step
		}
	}
	return values, nil
}
func parseCronNumber(text string, min, max uint32) (uint32, error) {
	if text == "" {
		return 0, fmt.Errorf("Invalid cron number: ")
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("Invalid cron number: %s", text)
		}
	}
	n, e := strconv.ParseUint(text, 10, 32)
	if e != nil {
		return 0, fmt.Errorf("Invalid cron number: %s", text)
	}
	v := uint32(n)
	if v < min || v > max {
		return 0, fmt.Errorf("Cron number out of range: %s", text)
	}
	return v, nil
}
func normalizeCronAlias(text string) string {
	switch text {
	case "@hourly":
		return "0 * * * *"
	case "@daily":
		return "0 0 * * *"
	case "@weekly":
		return "0 0 * * 0"
	case "@monthly":
		return "0 0 1 * *"
	default:
		return text
	}
}
func formatAgentCronJob(job AgentCronJob) string {
	next := "-"
	if job.NextRunAt != nil {
		next = *job.NextRunAt
	}
	last := "-"
	if job.LastRunAt != nil {
		last = *job.LastRunAt
	}
	words := strings.Fields(job.Prompt)
	preview := strings.Join(words, " ")
	runes := []rune(preview)
	if len(runes) > 80 {
		preview = string(runes[:80])
	}
	errorText := ""
	if job.LastError != nil {
		errorText = " error=" + *job.LastError
	}
	label := ""
	if job.Label != nil {
		label = " label=\"" + *job.Label + "\""
	}
	skipped := ""
	if job.LastSkippedAt != nil {
		skipped = " skipped=" + *job.LastSkippedAt
	}
	status := string(job.Status)
	return fmt.Sprintf("%s %s%s next=%s last=%s%s runs=%d schedule=\"%s\" prompt=\"%s\"%s", job.ID, status, label, next, last, skipped, job.RunCount, job.Schedule.Expression, preview, errorText)
}
func parseISOMillis(text string) (uint64, bool) {
	text = strings.TrimSpace(text)
	date, clock, ok := strings.Cut(text, "T")
	if !ok {
		return 0, false
	}
	parts := strings.Split(date, "-")
	if len(parts) != 3 {
		return 0, false
	}
	year, e := strconv.ParseInt(parts[0], 10, 64)
	if e != nil {
		return 0, false
	}
	month, e := strconv.ParseUint(parts[1], 10, 32)
	if e != nil {
		return 0, false
	}
	day, e := strconv.ParseUint(parts[2], 10, 32)
	if e != nil {
		return 0, false
	}
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return 0, false
	}
	base := time.Date(int(year), time.Month(month), int(day), 0, 0, 0, 0, time.UTC)
	tod, offset, ok := parseTimeWithOffset(clock)
	if !ok {
		return 0, false
	}
	ms := base.UnixMilli() + tod - offset
	return uint64(ms), true
}
func parseTimeWithOffset(text string) (int64, int64, bool) {
	clock, offset := text, int64(0)
	if strings.HasSuffix(clock, "Z") {
		clock = strings.TrimSuffix(clock, "Z")
	} else if i := strings.LastIndex(clock, "+"); i > 0 {
		var ok bool
		offset, ok = parseOffset(clock[i:])
		if !ok {
			return 0, 0, false
		}
		clock = clock[:i]
	} else if i := strings.LastIndex(clock, "-"); i > 0 {
		var ok bool
		offset, ok = parseOffset(clock[i:])
		if !ok {
			return 0, 0, false
		}
		clock = clock[:i]
	}
	parts := strings.Split(clock, ":")
	if len(parts) == 0 || len(parts) > 3 {
		return 0, 0, false
	}
	parse := func(s string) (int64, bool) { n, e := strconv.ParseInt(s, 10, 64); return n, e == nil }
	h, ok := parse(parts[0])
	if !ok {
		return 0, 0, false
	}
	m := int64(0)
	if len(parts) > 1 {
		m, ok = parse(parts[1])
		if !ok {
			return 0, 0, false
		}
	}
	sec, millis := int64(0), int64(0)
	if len(parts) > 2 {
		ss, f, has := strings.Cut(parts[2], ".")
		sec, ok = parse(ss)
		if !ok {
			return 0, 0, false
		}
		if has {
			millis, ok = fractionPad(f)
			if !ok {
				return 0, 0, false
			}
		}
	}
	if h > 23 || m > 59 || sec > 59 {
		return 0, 0, false
	}
	return h*3600000 + m*60000 + sec*1000 + millis, offset, true
}
func fractionPad(f string) (int64, bool) {
	if f == "" {
		return 0, false
	}
	for _, c := range f {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	if len(f) > 3 {
		f = f[:3]
	}
	for len(f) < 3 {
		f += "0"
	}
	n, e := strconv.ParseInt(f, 10, 64)
	return n, e == nil
}
func parseOffset(text string) (int64, bool) {
	sign := int64(1)
	if strings.HasPrefix(text, "+") {
		text = text[1:]
	} else if strings.HasPrefix(text, "-") {
		sign = -1
		text = text[1:]
	} else {
		return 0, false
	}
	parts := strings.Split(text, ":")
	if len(parts) < 1 {
		return 0, false
	}
	h, e := strconv.ParseInt(parts[0], 10, 64)
	if e != nil {
		return 0, false
	}
	m := int64(0)
	if len(parts) == 2 {
		m, e = strconv.ParseInt(parts[1], 10, 64)
		if e != nil {
			return 0, false
		}
	}
	return sign * (h*60 + m) * 60000, true
}
func civilTime(timestampMs uint64) (uint32, uint32, uint32, uint32, uint32) {
	t := time.UnixMilli(int64(timestampMs)).UTC()
	return uint32(t.Minute()), uint32(t.Hour()), uint32(t.Day()), uint32(t.Month()), uint32(t.Weekday())
}
func nextCronRun(expression string, after uint64) (uint64, error) {
	return nextCronRunAfter(expression, after)
}
func NextRunAtForSchedule(schedule AgentCronSchedule, after uint64) (*uint64, error) {
	switch schedule.Kind {
	case ScheduleKindOnce:
		return nil, nil
	case ScheduleKindInterval:
		if schedule.IntervalMs == nil || *schedule.IntervalMs == 0 {
			return nil, fmt.Errorf("Invalid interval schedule: %s", schedule.Expression)
		}
		v := saturatingAdd(after, *schedule.IntervalMs)
		return &v, nil
	case ScheduleKindCron:
		v, e := nextCronRunAfter(schedule.Expression, after)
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
	when, ok := parseISOMillis(*job.NextRunAt)
	return ok && when <= now
}

func ParseHeartbeatCommand(input string) (ParsedHeartbeatCommand, error) {
	text := strings.TrimSpace(input)
	if rest, ok := strings.CutPrefix(input, "/heartbeat"); ok && (rest == "" || unicode.IsSpace([]rune(rest)[0])) {
		text = strings.TrimSpace(rest)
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
	delivery, rest, err := consumeDeliveryOption(text)
	if err != nil {
		return ParsedHeartbeatCommand{}, err
	}
	if every, remaining, ok, err := consumeEveryOption(rest); err != nil {
		return ParsedHeartbeatCommand{}, err
	} else if ok {
		trailing, remaining, err := consumeDeliveryOption(remaining)
		if err != nil {
			return ParsedHeartbeatCommand{}, err
		}
		delivery = firstDelivery(trailing, delivery)
		if strings.TrimSpace(remaining) == "" {
			return ParsedHeartbeatCommand{}, heartbeatUsageError()
		}
		return ParsedHeartbeatCommand{Action: "set", Schedule: NormalizeHeartbeatSchedule(&every), Instruction: strings.TrimSpace(remaining), DeliveryMode: delivery}, nil
	}
	if every, remaining, ok := consumeLeadingEverySchedule(rest); ok {
		trailing, remaining, err := consumeDeliveryOption(remaining)
		if err != nil {
			return ParsedHeartbeatCommand{}, err
		}
		delivery = firstDelivery(trailing, delivery)
		if strings.TrimSpace(remaining) == "" {
			return ParsedHeartbeatCommand{}, heartbeatUsageError()
		}
		return ParsedHeartbeatCommand{Action: "set", Schedule: NormalizeHeartbeatSchedule(&every), Instruction: strings.TrimSpace(remaining), DeliveryMode: delivery}, nil
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return ParsedHeartbeatCommand{}, heartbeatUsageError()
	}
	return ParsedHeartbeatCommand{Action: "set", Schedule: DefaultHeartbeatSchedule, Instruction: rest, DeliveryMode: delivery}, nil
}
func heartbeatUsageError() error {
	return fmt.Errorf("Usage: /heartbeat [--every <interval>] [--steer|--follow-up] <instruction>")
}
func firstDelivery(first, second *DeliveryMode) *DeliveryMode {
	if first != nil {
		return first
	}
	return second
}
func consumeDeliveryOption(text string) (*DeliveryMode, string, error) {
	rest := strings.TrimSpace(text)
	lower := strings.ToLower(rest)
	if lower == "--deliver" || strings.HasSuffix(lower, " --deliver") {
		return nil, "", fmt.Errorf("Heartbeat delivery mode must be \\\"steer\\\" or \\\"follow_up\\\"")
	}
	var mode *DeliveryMode
	for {
		next, remaining, ok, err := consumeLeadingDeliveryFlag(rest)
		if err != nil {
			return nil, "", err
		}
		if !ok {
			break
		}
		mode = &next
		rest = strings.TrimSpace(remaining)
	}
	var trailing *DeliveryMode
	for {
		next, remaining, ok, err := consumeTrailingDeliveryFlag(rest)
		if err != nil {
			return nil, "", err
		}
		if !ok {
			break
		}
		if trailing == nil {
			trailing = &next
		}
		rest = strings.TrimSpace(remaining)
	}
	return firstDelivery(trailing, mode), rest, nil
}
func consumeLeadingDeliveryFlag(text string) (DeliveryMode, string, bool, error) {
	trimmed := strings.TrimLeftFunc(text, unicode.IsSpace)
	after, ok := strings.CutPrefix(trimmed, "--")
	if !ok {
		return "", text, false, nil
	}
	if value, ok := strings.CutPrefix(after, "deliver"); ok {
		if eq, ok := strings.CutPrefix(value, "="); ok {
			value = eq
		} else if len(value) > 0 && unicode.IsSpace([]rune(value)[0]) {
			value = strings.TrimLeftFunc(value, unicode.IsSpace)
		} else {
			value = ""
		}
		if value == "" {
			return "", "", false, fmt.Errorf("Heartbeat delivery mode must be \\\"steer\\\" or \\\"follow_up\\\"")
		}
		token, remaining := splitFirstToken(value)
		mode, err := parseDeliveryModeToken(token)
		return mode, remaining, true, err
	}
	for _, pair := range []struct {
		token string
		mode  DeliveryMode
	}{{"steer", DeliveryModeSteer}, {"follow-up", DeliveryModeFollowUp}, {"follow_up", DeliveryModeFollowUp}} {
		if value, ok := strings.CutPrefix(after, pair.token); ok {
			if value != "" && !unicode.IsSpace([]rune(value)[0]) {
				return "", "", false, fmt.Errorf("Heartbeat delivery mode must be \\\"steer\\\" or \\\"follow_up\\\"")
			}
			return pair.mode, value, true, nil
		}
	}
	return "", text, false, nil
}
func splitFirstToken(s string) (string, string) {
	i := strings.IndexFunc(s, unicode.IsSpace)
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimLeftFunc(s[i:], unicode.IsSpace)
}
func consumeTrailingDeliveryFlag(text string) (DeliveryMode, string, bool, error) {
	lower := strings.ToLower(text)
	for _, marker := range []string{" --deliver ", " --deliver="} {
		if i := strings.LastIndex(lower, marker); i >= 0 {
			token := strings.TrimSpace(text[i+len(marker):])
			if token != "" && !strings.ContainsFunc(token, unicode.IsSpace) {
				m, e := parseDeliveryModeToken(token)
				return m, text[:i], true, e
			}
		}
	}
	for _, token := range []string{"--follow-up", "--follow_up", "--steer"} {
		marker := " " + token
		if i := strings.LastIndex(lower, marker); i >= 0 && i+len(marker) == len(text) {
			m, e := parseDeliveryModeToken(token[2:])
			return m, text[:i], true, e
		}
	}
	return "", text, false, nil
}
func parseDeliveryModeToken(token string) (DeliveryMode, error) {
	switch strings.ToLower(strings.ReplaceAll(token, "-", "_")) {
	case "steer":
		return DeliveryModeSteer, nil
	case "follow_up":
		return DeliveryModeFollowUp, nil
	default:
		return "", fmt.Errorf("Heartbeat delivery mode must be \\\"steer\\\" or \\\"follow_up\\\"")
	}
}
func consumeEveryOption(text string) (string, string, bool, error) {
	trimmed := strings.TrimLeftFunc(text, unicode.IsSpace)
	rest, ok := strings.CutPrefix(trimmed, "--every")
	if !ok {
		return "", text, false, nil
	}
	if v, ok := strings.CutPrefix(rest, "="); ok {
		rest = v
	} else if len(rest) > 0 && unicode.IsSpace([]rune(rest)[0]) {
		_, size := utf8.DecodeRuneInString(rest)
		rest = rest[size:]
	} else if rest != "" {
		return "", text, false, nil
	}
	var interval, remainder string
	if strings.HasPrefix(rest, "\"") {
		tail := rest[1:]
		if i := strings.IndexByte(tail, '"'); i >= 0 {
			interval, remainder = tail[:i], tail[i+1:]
		} else {
			interval = tail
		}
	} else if strings.HasPrefix(rest, "'") {
		tail := rest[1:]
		if i := strings.IndexByte(tail, '\''); i >= 0 {
			interval, remainder = tail[:i], tail[i+1:]
		} else {
			interval = tail
		}
	} else {
		interval, remainder = splitFirstToken(rest)
	}
	if interval == "" {
		return "", "", false, heartbeatUsageError()
	}
	return interval, strings.TrimLeftFunc(remainder, unicode.IsSpace), true, nil
}
func consumeLeadingEverySchedule(text string) (string, string, bool) {
	lower := strings.ToLower(text)
	for _, prefix := range []string{"every ", "each "} {
		rest, ok := strings.CutPrefix(lower, prefix)
		if !ok {
			continue
		}
		token := strings.Fields(rest)
		if len(token) == 0 {
			continue
		}
		_, unit, ok := splitAmountUnit(token[0])
		if !ok || unit == "" || unitMultiplier(unit, true) == 0 {
			continue
		}
		consumed := len(prefix) + len(token[0])
		if consumed > len(text) {
			continue
		}
		remainder := strings.TrimSpace(text[consumed:])
		if after, ok := strings.CutPrefix(remainder, "--"); ok && (after == "" || unicode.IsSpace([]rune(after)[0])) {
			remainder = strings.TrimSpace(after)
		}
		return strings.TrimSpace(prefix) + " " + token[0], remainder, true
	}
	return "", "", false
}
