package daemon

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

const ContextTreeRefreshTTL = time.Second

type CachedContextTreeWalk struct {
	ComputedAt        time.Time
	SessionID         string
	LiveNodes         map[string]map[string]any
	Persisted         []map[string]any
	ExcludedSnapshots map[string]struct{}
}

type contextTreeRequest struct {
	sessionID   string
	sessionFile string
}

// ContextTreeCache keeps a completed walk separate from its refresh single-flight.
// State mutexes are never held while the walk callback runs.
type ContextTreeCache struct {
	stateMu       sync.Mutex
	state         *CachedContextTreeWalk
	refreshMu     sync.Mutex
	invalidatedMu sync.Mutex
	invalidated   map[string]struct{}
	pendingMu     sync.Mutex
	pending       *contextTreeRequest
	inFlightMu    sync.Mutex
	inFlight      string
}

func NewContextTreeCache() *ContextTreeCache {
	return &ContextTreeCache{invalidated: map[string]struct{}{}}
}

func (c *ContextTreeCache) ServeChildren(currentSessionID *string, snapshots []map[string]any) []map[string]any {
	c.stateMu.Lock()
	var cached *CachedContextTreeWalk
	if c.state != nil && currentSessionID != nil && c.state.SessionID == *currentSessionID {
		cached = c.state
	}
	c.stateMu.Unlock()
	c.invalidatedMu.Lock()
	invalidated := make(map[string]struct{}, len(c.invalidated))
	for id := range c.invalidated {
		invalidated[id] = struct{}{}
	}
	c.invalidatedMu.Unlock()
	deleted := func(n map[string]any) bool { id, _ := n["id"].(string); _, ok := invalidated[id]; return ok }
	persistedByID := map[string]map[string]any{}
	if cached != nil {
		for _, n := range cached.Persisted {
			if id, ok := n["id"].(string); ok {
				persistedByID[id] = n
			}
		}
	}
	out := make([]map[string]any, 0, len(snapshots))
	liveIDs := map[string]struct{}{}
	for _, snap := range snapshots {
		id, _ := snap["id"].(string)
		liveIDs[id] = struct{}{}
		_, dead := invalidated[id]
		excluded := false
		if cached != nil {
			_, excluded = cached.ExcludedSnapshots[contextTreeSnapshotKey(snap)]
		}
		if dead || excluded {
			continue
		}
		var node map[string]any
		if cached != nil {
			node = cached.LiveNodes[id]
			if node == nil {
				node = persistedByID[id]
			}
		}
		node = cloneContextNode(node)
		if node == nil {
			node = map[string]any{"ownUsage": emptyUsageValue(), "totalUsage": emptyUsageValue(), "children": []any{}}
		}
		for _, key := range []string{"id", "label", "status"} {
			if v, ok := snap[key]; ok {
				node[key] = v
			} else {
				node[key] = nil
			}
		}
		out = append(out, node)
	}
	if cached != nil {
		for _, n := range cached.LiveNodes {
			id, _ := n["id"].(string)
			_, live := liveIDs[id]
			if !live && !deleted(n) {
				out = append(out, cloneContextNode(n))
			}
		}
		for _, n := range cached.Persisted {
			id, ok := n["id"].(string)
			_, live := liveIDs[id]
			if (!ok || !live) && !deleted(n) {
				out = append(out, cloneContextNode(n))
			}
		}
	}
	return out
}

func (c *ContextTreeCache) InvalidateChild(id string) {
	c.stateMu.Lock()
	if c.state != nil {
		delete(c.state.LiveNodes, id)
		kept := c.state.Persisted[:0]
		for _, n := range c.state.Persisted {
			if n["id"] != id {
				kept = append(kept, n)
			}
		}
		c.state.Persisted = kept
	}
	c.stateMu.Unlock()
	c.invalidatedMu.Lock()
	c.invalidated[id] = struct{}{}
	c.invalidatedMu.Unlock()
}

// PokeRefresh starts at most one background walk. A pending request for another
// session is consumed by the completing task, so a session switch cannot strand it.
func (c *ContextTreeCache) PokeRefresh(ctx context.Context, sessionID *string, sessionFile string, walk func(context.Context, string, string) (*CachedContextTreeWalk, error)) {
	if sessionID == nil {
		return
	}
	c.stateMu.Lock()
	fresh := c.state != nil && c.state.SessionID == *sessionID && time.Since(c.state.ComputedAt) < ContextTreeRefreshTTL
	c.stateMu.Unlock()
	if fresh {
		return
	}
	req := contextTreeRequest{*sessionID, sessionFile}
	if !c.refreshMu.TryLock() {
		c.inFlightMu.Lock()
		running := c.inFlight
		c.inFlightMu.Unlock()
		if running != req.sessionID {
			c.pendingMu.Lock()
			c.pending = &req
			c.pendingMu.Unlock()
		}
		return
	}
	go func() {
		defer c.refreshMu.Unlock()
		for {
			c.inFlightMu.Lock()
			c.inFlight = req.sessionID
			c.inFlightMu.Unlock()
			c.stateMu.Lock()
			fresh := c.state != nil && c.state.SessionID == req.sessionID && time.Since(c.state.ComputedAt) < ContextTreeRefreshTTL
			c.stateMu.Unlock()
			if !fresh {
				result, err := walk(ctx, req.sessionID, req.sessionFile)
				if err == nil && result != nil {
					c.invalidatedMu.Lock()
					for id := range c.invalidated {
						delete(result.LiveNodes, id)
						kept := result.Persisted[:0]
						for _, n := range result.Persisted {
							if n["id"] != id {
								kept = append(kept, n)
							}
						}
						result.Persisted = kept
					}
					clear(c.invalidated)
					c.stateMu.Lock()
					result.ComputedAt = time.Now()
					c.state = result
					c.stateMu.Unlock()
					c.invalidatedMu.Unlock()
				}
			}
			c.pendingMu.Lock()
			next := c.pending
			c.pending = nil
			c.pendingMu.Unlock()
			if next == nil || next.sessionID == req.sessionID {
				break
			}
			req = *next
		}
		c.inFlightMu.Lock()
		c.inFlight = ""
		c.inFlightMu.Unlock()
	}()
}

func cloneContextNode(n map[string]any) map[string]any {
	if n == nil {
		return nil
	}
	out := make(map[string]any, len(n))
	for k, v := range n {
		out[k] = v
	}
	return out
}
func emptyUsageValue() map[string]any { return usageValue(0, 0, 0, 0, 0) }
func contextTreeSnapshotKey(n map[string]any) string {
	b, _ := json.Marshal([]any{n["id"], n["activeSessionId"], n["sessionDir"]})
	return string(b)
}
