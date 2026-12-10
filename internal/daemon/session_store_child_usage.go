package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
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
type ChildUsageRecovery struct {
	pending *UnconfirmedChildRow
	created map[string]struct{}
}
type UnconfirmedChildRow struct {
	path       string
	header     []byte
	identity   os.FileInfo
	start      int64
	prefixEnd  int64
	prefixTail []byte
	entry      SessionStoreEntry
	bytes      []byte
}
type childUsageRecoveryMode uint8

const (
	childUsageObserve childUsageRecoveryMode = iota
	childUsageConfirm
)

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
// A retry is idempotent, and an ambiguous failed write is resolved only against
// the frozen row and file prefix captured before the append.
func (s *SessionFile) AppendChildUsageOnce(rowID, targetID string, child Usage, origin *ChildUsageOrigin) (ChildUsageAppendResult, error) {
	if s.pendingRewrite {
		return ChildUsageAppendResult{}, fmt.Errorf("session branch replacement requires rewrite")
	}
	if rowID == "" {
		return ChildUsageAppendResult{}, fmt.Errorf("attribution ID must not be empty")
	}
	if err := s.confirmChildUsageWrite(); err != nil {
		return ChildUsageAppendResult{}, err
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
		created := false
		if _, ok := s.childUsageRecovery.created[rowID]; ok {
			delete(s.childUsageRecovery.created, rowID)
			created = true
		}
		return ChildUsageAppendResult{Created: created, Usage: current}, nil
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
	if _, err := os.Stat(s.Path); os.IsNotExist(err) {
		if err := s.rewriteWithEntry(&entry); err != nil {
			return ChildUsageAppendResult{}, err
		}
		s.pushChildUsageEntry(entry)
		s.hasPending = false
		s.publishStoreState()
		return ChildUsageAppendResult{Created: true, Usage: aggregate}, nil
	} else if err != nil {
		return ChildUsageAppendResult{}, err
	}
	receipt, err := s.newChildUsageReceipt(entry)
	if err != nil {
		return ChildUsageAppendResult{}, err
	}
	s.childUsageRecovery.pending = receipt
	if err = s.persistFixedEntry(receipt); err != nil {
		if recoveryErr := s.recoverChildUsageWrite(childUsageObserve); recoveryErr != nil {
			return ChildUsageAppendResult{}, fmt.Errorf("attribution remains unresolved: %w (append: %v)", recoveryErr, err)
		}
		return ChildUsageAppendResult{}, err
	}
	s.childUsageRecovery.pending = nil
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

func (s *SessionFile) newChildUsageReceipt(entry SessionStoreEntry) (*UnconfirmedChildRow, error) {
	if s.Path == "" {
		return nil, fmt.Errorf("session path is empty")
	}
	f, err := os.Open(s.Path)
	if err != nil {
		return nil, fmt.Errorf("open session for attribution: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	header, err := SessionHeaderLine(s.Header)
	if err != nil {
		return nil, err
	}
	encoded, err := marshalSessionLine(entry)
	if err != nil {
		return nil, err
	}
	encoded = append(encoded, '\n')
	receipt := &UnconfirmedChildRow{path: s.Path, header: header, identity: info, prefixEnd: info.Size(), entry: entry, bytes: encoded}
	tailLen := min(info.Size(), int64(16))
	receipt.prefixTail = make([]byte, tailLen)
	if tailLen > 0 {
		if _, err = f.ReadAt(receipt.prefixTail, info.Size()-tailLen); err != nil {
			return nil, err
		}
	}
	receipt.start = info.Size()
	if info.Size() > 0 && receipt.prefixTail[len(receipt.prefixTail)-1] != '\n' {
		receipt.start++
	}
	return receipt, nil
}

func (s *SessionFile) persistFixedEntry(receipt *UnconfirmedChildRow) error {
	if receipt.path != s.Path {
		return fmt.Errorf("attribution session changed")
	}
	file, err := os.OpenFile(receipt.path, os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(receipt.identity, info) || info.Size() != receipt.prefixEnd {
		return fmt.Errorf("attribution append prefix changed")
	}
	if receipt.start > receipt.prefixEnd {
		if _, err = file.Write([]byte{'\n'}); err != nil {
			return err
		}
	}
	if _, err = file.Write(receipt.bytes); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return fmt.Errorf("persist child usage attribution: %w", err)
	}
	s.pushChildUsageEntry(receipt.entry)
	return nil
}

func (s *SessionFile) recoverChildUsageWrite(mode childUsageRecoveryMode) error {
	receipt := s.childUsageRecovery.pending
	if receipt == nil {
		return nil
	}
	if s.Path != receipt.path {
		return fmt.Errorf("attribution recovery session changed")
	}
	file, err := os.OpenFile(receipt.path, os.O_RDWR|os.O_APPEND, 0600)
	if os.IsNotExist(err) {
		s.childUsageRecovery.pending = nil
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(receipt.identity, info) {
		return fmt.Errorf("attribution recovery file replaced")
	}
	actualHeader, ok := ReadSessionHeader(receipt.path)
	if !ok {
		return fmt.Errorf("attribution recovery header unreadable")
	}
	actualHeaderLine, err := SessionHeaderLine(actualHeader)
	if err != nil {
		return err
	}
	if !bytes.Equal(actualHeaderLine, receipt.header) {
		return fmt.Errorf("attribution recovery header changed")
	}
	if info.Size() < receipt.prefixEnd {
		return fmt.Errorf("attribution recovery prefix shrank")
	}
	if len(receipt.prefixTail) > 0 {
		tail := make([]byte, len(receipt.prefixTail))
		if _, err = file.ReadAt(tail, receipt.prefixEnd-int64(len(tail))); err != nil {
			return err
		}
		if !bytes.Equal(tail, receipt.prefixTail) {
			return fmt.Errorf("attribution recovery prefix changed")
		}
	}
	if info.Size() == receipt.prefixEnd || info.Size() == receipt.start {
		s.childUsageRecovery.pending = nil
		return nil
	}
	end := receipt.start + int64(len(receipt.bytes))
	if info.Size() < end {
		present := info.Size() - receipt.start
		if present <= 0 || present > int64(len(receipt.bytes)) {
			return fmt.Errorf("attribution recovery row incomplete")
		}
		partial := make([]byte, present)
		if _, err = file.ReadAt(partial, receipt.start); err != nil {
			return err
		}
		if !bytes.Equal(partial, receipt.bytes[:present]) {
			return fmt.Errorf("attribution recovery owned prefix conflicts")
		}
		if _, err = file.Write(receipt.bytes[present:]); err != nil {
			return err
		}
		if err = file.Sync(); err != nil {
			return err
		}
		info, err = file.Stat()
		if err != nil {
			return err
		}
		if info.Size() != end {
			return fmt.Errorf("attribution recovery tail changed during completion")
		}
	}
	actual := make([]byte, len(receipt.bytes))
	if _, err = file.ReadAt(actual, receipt.start); err != nil {
		return err
	}
	if !bytes.Equal(actual, receipt.bytes) {
		return fmt.Errorf("attribution recovery row conflicts")
	}
	if _, ok := s.Entry(receipt.entry.ID); !ok {
		s.pushChildUsageEntry(receipt.entry)
		if s.childUsageRecovery.created == nil {
			s.childUsageRecovery.created = make(map[string]struct{})
		}
		s.childUsageRecovery.created[receipt.entry.ID] = struct{}{}
	}
	if mode == childUsageConfirm {
		if err = file.Sync(); err != nil {
			return err
		}
		after, statErr := file.Stat()
		if statErr != nil {
			return statErr
		}
		current, statErr := os.Stat(receipt.path)
		if statErr != nil {
			return statErr
		}
		if !os.SameFile(after, current) {
			return fmt.Errorf("attribution confirmation file changed")
		}
		s.childUsageRecovery.pending = nil
		s.publishStoreState()
	}
	return nil
}

func (s *SessionFile) confirmChildUsageWrite() error {
	return s.recoverChildUsageWrite(childUsageConfirm)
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
