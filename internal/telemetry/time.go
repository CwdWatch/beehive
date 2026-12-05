package telemetry

import (
	"fmt"
	"time"
)

type EpochMs uint64

func Now() EpochMs {
	millis := time.Now().UnixMilli()
	if millis < 0 {
		return 0
	}
	return EpochMs(millis)
}

func (e EpochMs) ISO8601() string {
	totalSeconds := uint64(e) / 1000
	millisecond := uint64(e) % 1000
	days := int64(totalSeconds / 86_400)
	secondsOfDay := totalSeconds % 86_400
	year, month, day := civilFromDays(days)
	hour := secondsOfDay / 3600
	minute := (secondsOfDay / 60) % 60
	second := secondsOfDay % 60
	return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02d.%03dZ", year, month, day, hour, minute, second, millisecond)
}

// civilFromDays returns the proleptic Gregorian date for days since 1970-01-01.
func civilFromDays(days int64) (int64, int64, int64) {
	z := days + 719_468
	era := z / 146_097
	if z < 0 {
		era = (z - 146_096) / 146_097
	}
	daysOfEra := z - era*146_097
	yearOfEra := (daysOfEra - daysOfEra/1_460 + daysOfEra/36_524 - daysOfEra/146_096) / 365
	year := yearOfEra + era*400
	dayOfYear := daysOfEra - (365*yearOfEra + yearOfEra/4 - yearOfEra/100)
	monthPrime := (5*dayOfYear + 2) / 153
	day := dayOfYear - (153*monthPrime+2)/5 + 1
	month := monthPrime + 3
	if monthPrime >= 10 {
		month = monthPrime - 9
	}
	if month <= 2 {
		year++
	}
	return year, month, day
}
