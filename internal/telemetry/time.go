package telemetry

import "time"

type EpochMs uint64

func Now() EpochMs {
	millis := time.Now().UnixMilli()
	if millis < 0 {
		return 0
	}
	return EpochMs(millis)
}
func (e EpochMs) ISO8601() string {
	return time.UnixMilli(int64(e)).UTC().Format("2006-01-02T15:04:05.000Z")
}
