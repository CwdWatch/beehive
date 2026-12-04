package core

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"time"
)

// GenerateID returns an unused short session identifier.
func GenerateID(existing map[string]int) string {
	for i := 0; i < 100; i++ {
		var b [4]byte
		if _, e := rand.Read(b[:]); e != nil {
			continue
		}
		id := hex.EncodeToString(b[:])
		if _, ok := existing[id]; !ok {
			return id
		}
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// GetSessionFilePath returns the JSONL path for a session.
func GetSessionFilePath(dir, id string) string { return filepath.Join(dir, id+".jsonl") }

// FormatISONow formats UTC time with millisecond precision.
func FormatISONow() string { return FormatISO(time.Now().UnixMilli()) }

// FormatISO formats milliseconds since Unix epoch like JavaScript Date.toISOString.
func FormatISO(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

// CreateSessionID returns a timestamped UUID-shaped identifier.
func CreateSessionID() string {
	now := time.Now().UnixMilli()
	var b [10]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%08x-%04x-7%03x-%04x-%012x", uint64(now)>>16, uint16(now), uint16(b[0])<<4|uint16(b[1])>>4, uint16(b[2])<<8|uint16(b[3]), uint64(b[4])<<32|uint64(b[5])<<24|uint64(b[6])<<16|uint64(b[7])<<8|uint64(b[8]))
}
