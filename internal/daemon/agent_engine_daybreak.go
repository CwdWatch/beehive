package daemon

import (
	"context"
	"crypto/sha256"
	"time"

	"github.com/csmoke66/beehive/internal/ai"
)

// daybreakRefreshInterval bounds stale data when credentials or remote catalog
// contents change without a local model or catalog refresh notification.
const daybreakRefreshInterval = 30 * time.Second

type daybreakSelectionKey struct {
	provider, model string
	keyDigest       [32]byte
	hasKey          bool
}

type daybreakSnapshot struct {
	identity               daybreakSelectionKey
	epoch, catalogRevision uint64
	enabled                bool
	checkedAt              time.Time
}

type daybreakRefreshFlight struct{ done chan struct{} }

func (e *AgentSessionEngine) daybreakIdentity() daybreakSelectionKey {
	if e == nil || e.modelSelection == nil {
		return daybreakSelectionKey{}
	}
	selection := e.modelSelection.Current()
	var id daybreakSelectionKey
	if selection.Provider != nil {
		id.provider = *selection.Provider
	}
	if selection.Model != nil {
		id.model = *selection.Model
	}
	if selection.APIKey != nil {
		id.keyDigest = sha256.Sum256([]byte(*selection.APIKey))
		id.hasKey = true
	}
	return id
}

// PublishedDaybreakBlue returns the last matching result and never waits for a
// model catalog fetch. Unknown or invalidated results are false until refreshed.
func (e *AgentSessionEngine) PublishedDaybreakBlue() bool {
	if e == nil || e.modelSelection == nil || e.closed.Load() {
		return false
	}
	e.daybreakRequested.Store(true)
	identity, epoch := e.daybreakIdentity(), e.daybreakEpoch.Load()
	state := e.daybreakState.Load()
	matching := state != nil && state.identity == identity && state.epoch == epoch
	if !matching || state.catalogRevision != ai.CodexCatalogRevision() || time.Since(state.checkedAt) >= daybreakRefreshInterval {
		e.refreshDaybreakAsync()
	}
	return matching && state.enabled
}

func (e *AgentSessionEngine) invalidateDaybreak() {
	if e == nil {
		return
	}
	e.daybreakEpoch.Add(1)
	if e.daybreakRequested.Load() {
		e.refreshDaybreakAsync()
	}
}

func (e *AgentSessionEngine) refreshDaybreakAsync() {
	if e == nil || e.modelSelection == nil || e.closed.Load() {
		return
	}
	flight := &daybreakRefreshFlight{done: make(chan struct{})}
	if !e.daybreakFlight.CompareAndSwap(nil, flight) {
		return
	}
	identity, epoch := e.daybreakIdentity(), e.daybreakEpoch.Load()
	go func() {
		enabled := e.DaybreakBlue(context.Background())
		if identity == e.daybreakIdentity() && epoch == e.daybreakEpoch.Load() && !e.closed.Load() {
			e.daybreakState.Store(&daybreakSnapshot{identity: identity, epoch: epoch, catalogRevision: ai.CodexCatalogRevision(), enabled: enabled, checkedAt: time.Now()})
		}
		e.daybreakFlight.CompareAndSwap(flight, nil)
		// A model change while a refresh was in flight must start a new one.
		if !e.closed.Load() && (identity != e.daybreakIdentity() || epoch != e.daybreakEpoch.Load()) {
			e.refreshDaybreakAsync()
		}
		close(flight.done)
	}()
}
