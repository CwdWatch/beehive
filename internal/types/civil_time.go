package types

import "fmt"

func DaysFromCivil(year int64, month, day uint32) (int64, bool) {
	if year < -999999999 || year > 999999999 {
		return 0, false
	}
	y := year
	if month <= 2 {
		y--
	}
	era := floorDiv(y, 400)
	yoe := y - era*400
	mp := int64(month)
	if month > 2 {
		mp -= 3
	} else {
		mp += 9
	}
	doy := (153*mp+2)/5 + int64(day) - 1
	return era*146097 + yoe*365 + yoe/4 - yoe/100 + doy - 719468, true
}
func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}
func CivilFromDays(days int64) (int64, uint32, uint32) {
	z := days + 719468
	era := floorDiv(z, 146097)
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y := yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d := doy - (153*mp+2)/5 + 1
	m := mp + 3
	if mp >= 10 {
		m = mp - 9
	}
	if m <= 2 {
		y++
	}
	return y, uint32(m), uint32(d)
}
func CivilFromUnixSecs(s int64) (int64, uint32, uint32, uint32, uint32, uint32) {
	y, m, d := CivilFromDays(floorDiv(s, 86400))
	r := s - floorDiv(s, 86400)*86400
	return y, m, d, uint32(r / 3600), uint32(r % 3600 / 60), uint32(r % 60)
}
func IsoFromUnixMs(ms int64) string {
	y, m, d, h, mi, s := CivilFromUnixSecs(floorDiv(ms, 1000))
	rem := ms - floorDiv(ms, 1000)*1000
	return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02d.%03dZ", y, m, d, h, mi, s, rem)
}
