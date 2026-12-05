package cli

import (
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

type IncidentUsageError struct{ Message string }

func (e IncidentUsageError) Error() string { return e.Message }

type incidentEpochMS = int64

const incidentDayMS int64 = 86_400_000

// ParseIncidentTimeBound accepts an ISO date/time or a UTC HH:MM on today.
func ParseIncidentTimeBound(value string, nowMS int64, flag string) (int64, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return 0, IncidentUsageError{flag + " requires a time."}
	}
	invalid := func() (int64, error) {
		return 0, IncidentUsageError{fmt.Sprintf("Invalid time for %s: %q. Use \"2026-09-16T20:02\", \"2026-09-16\", or \"20:02\" (today, UTC).", flag, value)}
	}
	if len(raw) == 5 && raw[2] == ':' {
		hour, hourOK := digits(raw[:2])
		minute, minuteOK := digits(raw[3:])
		if hourOK && minuteOK {
			if hour > 23 || minute > 59 {
				return invalid()
			}
			midnight := nowMS - nowMS%incidentDayMS
			if nowMS < 0 && nowMS%incidentDayMS != 0 {
				midnight -= incidentDayMS
			}
			return midnight + int64(hour)*3_600_000 + int64(minute)*60_000, nil
		}
	}
	rest := raw
	year, ok := takeDigits(&rest, 4)
	if !ok || !strings.HasPrefix(rest, "-") {
		return invalid()
	}
	rest = rest[1:]
	month, ok := takeDigits(&rest, 2)
	if !ok || !strings.HasPrefix(rest, "-") {
		return invalid()
	}
	rest = rest[1:]
	day, ok := takeDigits(&rest, 2)
	if !ok {
		return invalid()
	}
	var hour, minute *uint32
	var second uint32
	var millis int64
	if len(rest) > 0 && (rest[0] == 'T' || rest[0] == ' ') {
		rest = rest[1:]
		parsedHour, ok := takeDigits(&rest, 2)
		if !ok {
			return invalid()
		}
		hour = &parsedHour
		if !strings.HasPrefix(rest, ":") {
			return invalid()
		}
		rest = rest[1:]
		parsedMinute, ok := takeDigits(&rest, 2)
		if !ok {
			return invalid()
		}
		minute = &parsedMinute
		if strings.HasPrefix(rest, ":") {
			rest = rest[1:]
			second, ok = takeDigits(&rest, 2)
			if !ok {
				return invalid()
			}
			if strings.HasPrefix(rest, ".") {
				rest = rest[1:]
				digitsText := ""
				for len(digitsText) < 3 && len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9' {
					digitsText += rest[:1]
					rest = rest[1:]
				}
				if digitsText == "" {
					return invalid()
				}
				for len(digitsText) < 3 {
					digitsText += "0"
				}
				fraction, ok := digits(digitsText)
				if !ok {
					return invalid()
				}
				millis = int64(fraction)
			}
		}
	}
	var offsetMinutes int64
	if rest != "" && rest != "Z" {
		sign := int64(0)
		if rest[0] == '+' {
			sign = 1
		} else if rest[0] == '-' {
			sign = -1
		} else {
			return invalid()
		}
		rest = rest[1:]
		zoneHour, ok := takeDigits(&rest, 2)
		if !ok {
			return invalid()
		}
		zoneMinute := uint32(0)
		if strings.HasPrefix(rest, ":") {
			rest = rest[1:]
			zoneMinute, ok = takeDigits(&rest, 2)
			if !ok {
				return invalid()
			}
		} else if len(rest) >= 2 && rest[0] >= '0' && rest[0] <= '9' && rest[1] >= '0' && rest[1] <= '9' {
			zoneMinute, ok = takeDigits(&rest, 2)
			if !ok {
				return invalid()
			}
		}
		if rest != "" || zoneMinute >= 60 {
			return invalid()
		}
		offset := int64(zoneHour)*60 + int64(zoneMinute)
		if offset >= 24*60 {
			return invalid()
		}
		offsetMinutes = sign * offset
	}
	days, ok := types.DaysFromCivil(int64(year), month, day)
	if !ok {
		return invalid()
	}
	baseMS := days*incidentDayMS + millis
	if hour != nil {
		baseMS += int64(*hour) * 3_600_000
	}
	if minute != nil {
		baseMS += int64(*minute) * 60_000
	}
	baseMS += int64(second) * 1_000
	checkYear, checkMonth, checkDay, checkHour, checkMinute, _ := utcParts(baseMS)
	if checkYear != int64(year) || checkMonth != month || checkDay != day || (hour != nil && checkHour != *hour) || (minute != nil && checkMinute != *minute) {
		return invalid()
	}
	return baseMS - offsetMinutes*60_000, nil
}
func digits(text string) (uint32, bool) {
	if text == "" {
		return 0, false
	}
	var value uint32
	for _, digit := range []byte(text) {
		if digit < '0' || digit > '9' {
			return 0, false
		}
		value = value*10 + uint32(digit-'0')
	}
	return value, true
}
func takeDigits(rest *string, length int) (uint32, bool) {
	if len(*rest) < length {
		return 0, false
	}
	parsed, ok := digits((*rest)[:length])
	if !ok {
		return 0, false
	}
	*rest = (*rest)[length:]
	return parsed, true
}
func utcParts(ms incidentEpochMS) (int64, uint32, uint32, uint32, uint32, uint32) {
	days := ms / incidentDayMS
	dayRemainder := ms % incidentDayMS
	if dayRemainder < 0 {
		days--
		dayRemainder += incidentDayMS
	}
	year, month, day := types.CivilFromDays(days)
	seconds := dayRemainder / 1000
	return year, month, day, uint32(seconds / 3600), uint32(seconds / 60 % 60), uint32(seconds % 60)
}

// FormatIncidentTime renders a UTC timeline stamp as MM-DD HH:MM:SS.
func FormatIncidentTime(ms int64) string {
	_, month, day, hour, minute, second := utcParts(ms)
	return fmt.Sprintf("%02d-%02d %02d:%02d:%02d", month, day, hour, minute, second)
}
