package ai

import (
	"math"
	"strconv"
	"strings"
	"time"
)

func retryHeaderValue(headers map[string]string, name string) (string, bool) {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value, true
		}
	}
	return "", false
}

// ParseRetryAfterMS parses retry-after-ms, seconds-based retry-after, and IMF-fixdate values.
func ParseRetryAfterMS(headers map[string]string) *uint64 {
	if raw, ok := retryHeaderValue(headers, "retry-after-ms"); ok {
		if ms, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(ms) && !math.IsInf(ms, 0) && ms >= 0 {
			value := saturatingUint64(ms)
			return &value
		}
	}
	raw, ok := retryHeaderValue(headers, "retry-after")
	if !ok {
		return nil
	}
	if seconds, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(seconds) && !math.IsInf(seconds, 0) && seconds >= 0 {
		value := saturatingUint64(seconds * 1000)
		return &value
	}
	date, ok := parseRetryHTTPDate(raw)
	if !ok {
		return nil
	}
	wait := date - time.Now().UnixMilli()
	if wait < 0 {
		wait = 0
	}
	value := uint64(wait)
	return &value
}
func saturatingUint64(v float64) uint64 {
	if v >= float64(math.MaxUint64) {
		return math.MaxUint64
	}
	return uint64(v)
}
func parseRetryHTTPDate(raw string) (int64, bool) {
	parts := strings.Fields(raw)
	if len(parts) < 6 {
		return 0, false
	}
	day, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, false
	}
	months := map[string]int64{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
	month, ok := months[strings.ToLower(parts[2])]
	if !ok {
		return 0, false
	}
	year, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return 0, false
	}
	clock := strings.Split(parts[4], ":")
	if len(clock) < 3 {
		return 0, false
	}
	h, e1 := strconv.ParseInt(clock[0], 10, 64)
	m, e2 := strconv.ParseInt(clock[1], 10, 64)
	s, e3 := strconv.ParseInt(clock[2], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil {
		return 0, false
	}
	return (daysFromCivil(year, month, day)*86400 + h*3600 + m*60 + s) * 1000, true
}
func daysFromCivil(year, month, day int64) int64 {
	y := year
	if month <= 2 {
		y--
	}
	era := y / 400
	if y < 0 {
		era = (y - 399) / 400
	}
	yoe := y - era*400
	mp := (month + 9) % 12
	doy := (153*mp+2)/5 + day - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}
