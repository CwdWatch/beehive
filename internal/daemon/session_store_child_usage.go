package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
)

type childUsageWire struct {
	Input       uint64         `json:"input"`
	Output      uint64         `json:"output"`
	CacheRead   uint64         `json:"cacheRead"`
	CacheWrite  uint64         `json:"cacheWrite"`
	TotalTokens uint64         `json:"totalTokens"`
	Cost        childUsageCost `json:"cost"`
}
type childUsageCost struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Total      float64 `json:"total"`
}

type ChildUsageAppendResult struct {
	Created bool
	Usage   Usage
}

func childUsageToWire(usage Usage) childUsageWire {
	return childUsageWire{Input: usage.Input, Output: usage.Output, CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite,
		TotalTokens: usage.TotalTokens, Cost: childUsageCost{Input: usage.Cost.Input, Output: usage.Cost.Output,
			CacheRead: usage.Cost.CacheRead, CacheWrite: usage.Cost.CacheWrite, Total: usage.Cost.Total}}
}
func childUsageFromWire(w childUsageWire) Usage {
	return Usage{Input: w.Input, Output: w.Output, CacheRead: w.CacheRead, CacheWrite: w.CacheWrite,
		TotalTokens: w.TotalTokens, Cost: UsageCost{Input: w.Cost.Input, Output: w.Cost.Output,
			CacheRead: w.Cost.CacheRead, CacheWrite: w.Cost.CacheWrite, Total: w.Cost.Total}}
}
func addChildUsage(target, child Usage) Usage {
	contextTokens := target.TotalTokens
	if contextTokens == 0 {
		contextTokens = target.Input + target.Output + target.CacheRead + target.CacheWrite
	}
	addSessionUsage(&target, child)
	target.TotalTokens = contextTokens
	return target
}

// AppendChildUsageOnce records a child usage row under its stable report ID.
// A retry is idempotent.
func (s *SessionFile) AppendChildUsageOnce(rowID, targetID string, child Usage, origin *ChildUsageOrigin) (ChildUsageAppendResult, error) {
	if s.pendingRewrite {
		return ChildUsageAppendResult{}, fmt.Errorf("session branch replacement requires rewrite")
	}
	if rowID == "" {
		return ChildUsageAppendResult{}, fmt.Errorf("attribution ID must not be empty")
	}
	if existing, ok := s.Entry(rowID); ok {
		if existing.Type != "child_usage_attributed" {
			return ChildUsageAppendResult{}, fmt.Errorf("attribution ID collision")
		}
		var payload struct {
			TargetID   string            `json:"targetId"`
			ChildUsage childUsageWire    `json:"childUsage"`
			Origin     *ChildUsageOrigin `json:"origin"`
		}
		if err := json.Unmarshal(marshalRawMap(existing.Fields), &payload); err != nil {
			return ChildUsageAppendResult{}, fmt.Errorf("decode existing attribution: %w", err)
		}
		want, err := json.Marshal(childUsageToWire(child))
		if err != nil {
			return ChildUsageAppendResult{}, err
		}
		got, err := json.Marshal(payload.ChildUsage)
		if err != nil {
			return ChildUsageAppendResult{}, err
		}
		if payload.TargetID != targetID || !bytes.Equal(want, got) || !sameChildUsageOrigin(payload.Origin, origin) {
			return ChildUsageAppendResult{}, fmt.Errorf("attribution ID collision")
		}
		current, err := s.childUsageTarget(targetID)
		if err != nil {
			return ChildUsageAppendResult{}, err
		}
		return ChildUsageAppendResult{Usage: current}, nil
	}
	current, err := s.childUsageTarget(targetID)
	if err != nil {
		return ChildUsageAppendResult{}, err
	}
	aggregate := addChildUsage(current, child)
	childJSON, err := json.Marshal(childUsageToWire(child))
	if err != nil {
		return ChildUsageAppendResult{}, err
	}
	aggregateJSON, err := json.Marshal(childUsageToWire(aggregate))
	if err != nil {
		return ChildUsageAppendResult{}, err
	}
	fields := map[string]json.RawMessage{"targetId": mustJSONString(targetID), "childUsage": childJSON, "aggregateUsage": aggregateJSON}
	if origin != nil {
		fields["origin"], err = json.Marshal(*origin)
		if err != nil {
			return ChildUsageAppendResult{}, err
		}
	}
	entry := SessionStoreEntry{Type: "child_usage_attributed", ID: rowID, ParentID: s.ActiveLeafID(), Timestamp: NowISO(), Fields: fields}
	if s.Path == "" {
		s.pushChildUsageEntry(entry)
		s.publishStoreAppend(entry)
		return ChildUsageAppendResult{Created: true, Usage: aggregate}, nil
	}
	store, err := core.DefaultTranscripts()
	if err != nil {
		return ChildUsageAppendResult{}, err
	}
	sessionID := core.SessionIDFromRef(s.Path)
	if _, err := store.Header(context.Background(), sessionID); err != nil {
		if !errors.Is(err, core.ErrNoTranscript) {
			return ChildUsageAppendResult{}, err
		}
		if err := s.rewriteWithEntry(&entry); err != nil {
			return ChildUsageAppendResult{}, err
		}
		s.pushChildUsageEntry(entry)
		s.hasPending = false
		s.publishStoreState()
		return ChildUsageAppendResult{Created: true, Usage: aggregate}, nil
	}
	line, err := marshalSessionLine(entry)
	if err != nil {
		return ChildUsageAppendResult{}, err
	}
	if err := store.AppendUnique(context.Background(), sessionID, rowID, string(line)); err != nil {
		return ChildUsageAppendResult{}, err
	}
	s.pushChildUsageEntry(entry)
	s.publishStoreAppend(entry)
	return ChildUsageAppendResult{Created: true, Usage: aggregate}, nil
}

func (s *SessionFile) childUsageTarget(targetID string) (Usage, error) {
	entry, ok := s.Entry(targetID)
	if !ok {
		return Usage{}, fmt.Errorf("child attribution target is missing")
	}
	var message struct {
		Role  string         `json:"role"`
		Usage childUsageWire `json:"usage"`
	}
	if entry.Type != "message" || json.Unmarshal(entry.Fields["message"], &message) != nil || message.Role != "assistant" {
		return Usage{}, fmt.Errorf("child attribution target is not an assistant")
	}
	return childUsageFromWire(message.Usage), nil
}

func (s *SessionFile) pushChildUsageEntry(entry SessionStoreEntry) {
	s.appendIndexedEntry(entry)
	s.LeafID = entry.ID
}
func sameChildUsageOrigin(a, b *ChildUsageOrigin) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func mustJSONString(value string) []byte { encoded, _ := json.Marshal(value); return encoded }
