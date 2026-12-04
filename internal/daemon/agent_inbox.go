package daemon

import "sync"

// InboxStore is the worker-facing subset of the session inbox store.
type InboxStore interface {
	Push(notice any, atMS uint64) any
}

// AgentInboxSlots publishes the inbox belonging to the current session. All
// publication and identity checks share the same lock as retirement.
type AgentInboxSlots struct {
	mu       sync.Mutex
	inbox    InboxStore
	readHook func()
}

func (s *AgentInboxSlots) SetInbox(inbox InboxStore) { s.mu.Lock(); s.inbox = inbox; s.mu.Unlock() }
func (s *AgentInboxSlots) ClearInbox()               { s.mu.Lock(); s.inbox = nil; s.mu.Unlock() }
func (s *AgentInboxSlots) Inbox() InboxStore         { s.mu.Lock(); defer s.mu.Unlock(); return s.inbox }
func (s *AgentInboxSlots) SetReadHook(hook func())   { s.mu.Lock(); s.readHook = hook; s.mu.Unlock() }
func (s *AgentInboxSlots) ReadHook() func()          { s.mu.Lock(); defer s.mu.Unlock(); return s.readHook }
func (s *AgentInboxSlots) IsLive(inbox InboxStore) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return inbox != nil && s.inbox == inbox
}
func (s *AgentInboxSlots) PushToLive(inbox InboxStore, notice any, atMS uint64) (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if inbox == nil || s.inbox != inbox {
		return nil, false
	}
	return inbox.Push(notice, atMS), true
}
