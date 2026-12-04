package daemon

import (
	"context"
	"reflect"
	"sync"
	"time"
)

const InboxReminderDisabledPollMS uint64 = 60000

type InboxStore interface {
	Push(notice any, atMS uint64) any
}
type InboxReadHook func()

// AgentInboxSlots synchronizes inbox publication with pushes and retirement.
type AgentInboxSlots struct {
	mu       sync.Mutex
	inbox    InboxStore
	readHook InboxReadHook
}

func (s *AgentInboxSlots) SetInbox(inbox InboxStore) { s.mu.Lock(); s.inbox = inbox; s.mu.Unlock() }
func (s *AgentInboxSlots) ClearInbox()               { s.mu.Lock(); s.inbox = nil; s.mu.Unlock() }
func (s *AgentInboxSlots) Inbox() InboxStore         { s.mu.Lock(); defer s.mu.Unlock(); return s.inbox }
func (s *AgentInboxSlots) SetReadHook(hook InboxReadHook) {
	s.mu.Lock()
	s.readHook = hook
	s.mu.Unlock()
}
func (s *AgentInboxSlots) ReadHook() InboxReadHook {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readHook
}
func (s *AgentInboxSlots) IsLive(inbox InboxStore) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sameInbox(s.inbox, inbox)
}
func (s *AgentInboxSlots) PushToLive(inbox InboxStore, notice any, atMS uint64) (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !sameInbox(s.inbox, inbox) {
		return nil, false
	}
	return inbox.Push(notice, atMS), true
}
func sameInbox(a, b InboxStore) bool {
	if a == nil || b == nil {
		return false
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() {
		return false
	}
	switch va.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return va.Pointer() == vb.Pointer()
	default:
		return va.Type().Comparable() && va.Interface() == vb.Interface()
	}
}

// AgentInboxSettings supplies the fresh settings reads needed for each reminder cycle.
type AgentInboxSettings interface {
	ReminderIntervalMS() uint64
	InboxEnabled() bool
}

// AgentInboxReminderSession exposes session-scoped inbox state to the reminder task.
type AgentInboxReminderSession interface {
	SessionIsClosed() bool
	Inbox() InboxStore
}

// AgentInboxReminderAdmitter performs the worker's atomic queue admission.
type AgentInboxReminderAdmitter interface {
	AdmitInboxReminder(inbox InboxStore, session AgentInboxReminderSession)
}

// SpawnInboxReminder repeats non-low unread inbox notices until ctx closes. Settings are re-read
// before and after each wait so disabling a reminder or the inbox takes effect immediately.
func SpawnInboxReminder(ctx context.Context, session AgentInboxReminderSession, settings AgentInboxSettings, admitter AgentInboxReminderAdmitter) {
	go func() {
		for {
			interval := settings.ReminderIntervalMS()
			wait := interval
			if wait == 0 {
				wait = InboxReminderDisabledPollMS
			}
			timer := time.NewTimer(time.Duration(wait) * time.Millisecond)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					<-timer.C
				}
				return
			case <-timer.C:
			}
			if interval == 0 || settings.ReminderIntervalMS() == 0 || session.SessionIsClosed() || !settings.InboxEnabled() {
				continue
			}
			inbox := session.Inbox()
			if inbox == nil {
				continue
			}
			admitter.AdmitInboxReminder(inbox, session)
		}
	}()
}
