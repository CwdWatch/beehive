package cli

import (
	"time"
)

// NowMs returns milliseconds since the Unix epoch.
func NowMs() uint64 { return uint64(time.Now().UnixMilli()) }

// NowIso8601 returns UTC time with millisecond precision.
func NowIso8601() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }
