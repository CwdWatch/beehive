package telemetry

import "time"

type EpochMs uint64

func Now() EpochMs { return EpochMs(time.Now().UnixMilli()) }
func (e EpochMs) ISO8601() string {
	return time.UnixMilli(int64(e)).UTC().Format("2006-01-02T15:04:05.000Z")
}
