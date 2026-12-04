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
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return formatUUID(b)
}

// GetSessionFilePath returns the JSONL path for a session.
func GetSessionFilePath(dir, id string) string { return filepath.Join(dir, id+".jsonl") }

// FormatISONow formats UTC time with millisecond precision.
func FormatISONow() string { return FormatISO(time.Now().UnixMilli()) }

// FormatISO formats milliseconds since Unix epoch like JavaScript Date.toISOString.
func FormatISO(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

// CreateSessionID returns a timestamp-ordered UUIDv7 identifier.
func CreateSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	ms := uint64(time.Now().UnixMilli())
	for i := 5; i >= 0; i-- {
		b[i] = byte(ms)
		ms >>= 8
	}
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80
	return formatUUID(b)
}

func formatUUID(b [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
