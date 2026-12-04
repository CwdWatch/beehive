package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"
)

const (
	RLMChildTerminalNoticeCustomType = "rlm_child_terminal_notice"
	RLMChildFailureCustomType        = "rlm_child_failure"
	childNoticeMintTTL               = time.Minute
)

var reservedChildStatusCustomTypes = [...]string{RLMChildTerminalNoticeCustomType, RLMChildFailureCustomType}
var childNoticeMints = struct {
	sync.Mutex
	issued map[string]time.Time
}{issued: make(map[string]time.Time)}

// IsReservedChildStatusCustomType reports exact, case-sensitive reserved type matches.
func IsReservedChildStatusCustomType(row map[string]any) bool {
	kind, ok := row["customType"].(string)
	if !ok {
		return false
	}
	return kind == RLMChildTerminalNoticeCustomType || kind == RLMChildFailureCustomType
}

// IsReservedChildStatusJSON performs the same test on a JSON row.
func IsReservedChildStatusJSON(row json.RawMessage) bool {
	var value map[string]any
	return json.Unmarshal(row, &value) == nil && IsReservedChildStatusCustomType(value)
}

// ReservedIntakeError is the stable client-facing validation error.
func ReservedIntakeError() string {
	return "Invalid customMessage: the rlm_child_terminal_notice/rlm_child_failure custom types are reserved for daemon-injected RLM child status notices"
}

// MintChildStatusNoticeCapability issues an unguessable single-use capability.
func MintChildStatusNoticeCapability() string {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		panic(err)
	}
	key := hex.EncodeToString(nonce[:])
	now := time.Now()
	childNoticeMints.Lock()
	defer childNoticeMints.Unlock()
	for token, created := range childNoticeMints.issued {
		if now.Sub(created) >= childNoticeMintTTL {
			delete(childNoticeMints.issued, token)
		}
	}
	childNoticeMints.issued[key] = now
	return key
}

// ConsumeChildStatusNoticeCapability accepts an issued token once only.
func ConsumeChildStatusNoticeCapability(nonce string) bool {
	if nonce == "" {
		return false
	}
	childNoticeMints.Lock()
	defer childNoticeMints.Unlock()
	issued, ok := childNoticeMints.issued[nonce]
	if !ok {
		return false
	}
	delete(childNoticeMints.issued, nonce)
	return time.Since(issued) < childNoticeMintTTL
}
