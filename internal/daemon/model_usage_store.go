package daemon

import (
	"context"
	"sync"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// workerModelUsageStore sends model bills to the same writer as other worker rows.
// Child attribution and assistant lookup continue to use the session engine store.
type workerModelUsageStore struct {
	core.RlmChildUsageStore
	persist func(string, core.ModelUsage) error
	mu      sync.RWMutex
	billed  func(core.BilledRow)
}

func (s *workerModelUsageStore) ObserveBilledRows(ctx context.Context, sink func(core.BilledRow)) error {
	if err := s.RlmChildUsageStore.ObserveBilledRows(ctx, sink); err != nil {
		return err
	}
	s.mu.Lock()
	s.billed = sink
	s.mu.Unlock()
	return nil
}

func (s *workerModelUsageStore) AppendModelUsage(ctx context.Context, sessionID string, usage core.ModelUsage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.persist(sessionID, usage); err != nil {
		return err
	}
	s.mu.RLock()
	sink := s.billed
	s.mu.RUnlock()
	if sink != nil {
		u := usage.Usage
		row := core.BilledRow{Usage: types.Usage{
			Input: u.InputTokens, Output: u.OutputTokens, CacheRead: u.CacheRead,
			CacheWrite: u.CacheWrite, TotalTokens: u.TotalTokens, Cost: u.Cost,
		}}
		if usage.Provider != "" && usage.ModelID != "" {
			row.Model = &[2]string{usage.Provider, usage.ModelID}
		}
		sink(row)
	}
	return nil
}
