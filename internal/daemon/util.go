package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync/atomic"
	"time"
)

var displayIDFallbackCounter atomic.Uint64

// NewDisplayID returns the final twelve hexadecimal characters of a random UUID.
func NewDisplayID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%012x", (uint64(time.Now().UnixNano())^displayIDFallbackCounter.Add(1))&0xffffffffffff)
	}
	s := hex.EncodeToString(b[:])
	return s[len(s)-12:]
}

// NowMS returns milliseconds since the Unix epoch.
func NowMS() uint64 { return uint64(time.Now().UnixMilli()) }

// NowISO returns an RFC3339 UTC timestamp with millisecond precision.
func NowISO() string { return ISOFromUnixMS(NowMS()) }

// ISOFromUnixMS formats epoch milliseconds as an ISO UTC timestamp.
func ISOFromUnixMS(ms uint64) string {
	return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z")
}

// ISOToUnixMS parses the timestamp shape emitted by NowISO; invalid dates return false.
func ISOToUnixMS(value string) (uint64, bool) {
	if len(value) < 19 || value[4] != '-' || value[7] != '-' || (value[10] != 'T' && value[10] != ' ') || value[13] != ':' || value[16] != ':' {
		return 0, false
	}
	layout := "2006-01-02T15:04:05"
	if value[10] == ' ' {
		layout = "2006-01-02 15:04:05"
	}
	base := value[:19]
	t, err := time.ParseInLocation(layout, base, time.UTC)
	if err != nil {
		return 0, false
	}
	var millis int64
	if len(value) > 20 && value[19] == '.' {
		i := 20
		for i < len(value) && value[i] >= '0' && value[i] <= '9' {
			i++
		}
		if i == 20 {
			return 0, false
		}
		digits := value[20:i]
		if len(digits) > 3 {
			digits = digits[:3]
		}
		for len(digits) < 3 {
			digits += "0"
		}
		millis64, err := time.ParseDuration(digits + "ms")
		if err != nil {
			return 0, false
		}
		millis = int64(millis64 / time.Millisecond)
	}
	ms := t.Unix()*1000 + millis
	if ms < 0 {
		return 0, false
	}
	return uint64(ms), true
}
