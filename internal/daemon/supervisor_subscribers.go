package daemon

import (
	"encoding/json"
	"sync"
)

type subscriberEntry struct {
	queue      chan json.RawMessage
	loggedFull bool
}

// PublishOutcome reports queued frames and first drops in each full-queue stall cycle.
type PublishOutcome struct {
	Delivered int
	Lagged    []string
}

// SessionSubscribers routes session events to the clients attached at publish time.
type SessionSubscribers struct {
	mu       sync.Mutex
	sessions map[string]map[string]*subscriberEntry
}

// ClientSubscriptions tracks one connection's attached sessions and bounded event queue.
type ClientSubscriptions struct {
	mu           sync.Mutex
	connectionID string
	sessions     []string
	Queue        chan json.RawMessage
}

func NewSessionSubscribers() *SessionSubscribers {
	return &SessionSubscribers{sessions: make(map[string]map[string]*subscriberEntry)}
}
func NewClientSubscriptions(connectionID string, capacity int) *ClientSubscriptions {
	return &ClientSubscriptions{connectionID: connectionID, Queue: make(chan json.RawMessage, capacity)}
}
func (c *ClientSubscriptions) SessionIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sessions...)
}
func (c *ClientSubscriptions) Contains(sessionID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range c.sessions {
		if id == sessionID {
			return true
		}
	}
	return false
}

// Attach adds the session to the client view before publishing it in the routing index.
func (c *ClientSubscriptions) Attach(registry *SessionSubscribers, sessionID string) {
	c.mu.Lock()
	found := false
	for _, id := range c.sessions {
		if id == sessionID {
			found = true
			break
		}
	}
	if !found {
		c.sessions = append(c.sessions, sessionID)
	}
	c.mu.Unlock()
	registry.register(sessionID, c.connectionID, c.Queue)
}

// Detach removes the routing entry before the client-side session marker.
func (c *ClientSubscriptions) Detach(registry *SessionSubscribers, sessionID string) {
	registry.unregister(sessionID, c.connectionID)
	c.mu.Lock()
	kept := c.sessions[:0]
	for _, id := range c.sessions {
		if id != sessionID {
			kept = append(kept, id)
		}
	}
	c.sessions = kept
	c.mu.Unlock()
}

func (r *SessionSubscribers) register(sessionID, connectionID string, queue chan json.RawMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions == nil {
		r.sessions = make(map[string]map[string]*subscriberEntry)
	}
	if r.sessions[sessionID] == nil {
		r.sessions[sessionID] = make(map[string]*subscriberEntry)
	}
	r.sessions[sessionID][connectionID] = &subscriberEntry{queue: queue}
}
func (r *SessionSubscribers) unregister(sessionID, connectionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.sessions[sessionID], connectionID)
	if len(r.sessions[sessionID]) == 0 {
		delete(r.sessions, sessionID)
	}
}

// Rebind atomically moves the registry entry and keeps the connection's attached status.
func (c *ClientSubscriptions) Rebind(registry *SessionSubscribers, selector, current string) bool {
	if !c.Contains(selector) {
		return false
	}
	registry.mu.Lock()
	if entries := registry.sessions[selector]; entries != nil {
		delete(entries, c.connectionID)
		if len(entries) == 0 {
			delete(registry.sessions, selector)
		}
	}
	if registry.sessions[current] == nil {
		registry.sessions[current] = make(map[string]*subscriberEntry)
	}
	registry.sessions[current][c.connectionID] = &subscriberEntry{queue: c.Queue}
	registry.mu.Unlock()
	c.mu.Lock()
	kept := c.sessions[:0]
	for _, id := range c.sessions {
		if id != selector {
			kept = append(kept, id)
		}
	}
	found := false
	for _, id := range kept {
		if id == current {
			found = true
		}
	}
	if !found {
		kept = append(kept, current)
	}
	c.sessions = kept
	c.mu.Unlock()
	return true
}

// Publish enqueues to all current subscribers and reports only first full-queue drops.
func (r *SessionSubscribers) Publish(sessionID string, payload json.RawMessage) PublishOutcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out PublishOutcome
	entries := r.sessions[sessionID]
	for id, entry := range entries {
		select {
		case entry.queue <- payload:
			out.Delivered++
			entry.loggedFull = false
		default:
			if !entry.loggedFull {
				entry.loggedFull = true
				out.Lagged = append(out.Lagged, id)
			}
		}
	}
	return out
}
