package daemon

import (
	"context"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

const InboxReminderDisabledPollMS uint64 = 60_000

// AgentInboxSlots synchronizes durable inbox pushes with publication and retirement.
type AgentInboxSlots struct {
	mu       sync.Mutex
	inbox    *core.SessionInbox
	readHook func()
}

func (s *AgentInboxSlots) SetInbox(inbox *core.SessionInbox) {
	s.mu.Lock()
	s.inbox = inbox
	s.mu.Unlock()
}
func (s *AgentInboxSlots) ClearInbox() { s.mu.Lock(); s.inbox = nil; s.mu.Unlock() }
func (s *AgentInboxSlots) Inbox() *core.SessionInbox {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inbox
}
func (s *AgentInboxSlots) SetReadHook(hook func()) { s.mu.Lock(); s.readHook = hook; s.mu.Unlock() }
func (s *AgentInboxSlots) ReadHook() func()        { s.mu.Lock(); defer s.mu.Unlock(); return s.readHook }
func (s *AgentInboxSlots) IsLive(inbox *core.SessionInbox) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inbox != nil && s.inbox == inbox
}

// PushToLive rechecks identity under the slot lock, which also serializes with ClearInbox.
func (s *AgentInboxSlots) PushToLive(inbox *core.SessionInbox, notice core.InboxNotice, atMS uint64) (core.InboxMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inbox == nil || s.inbox != inbox {
		return core.InboxMessage{}, false
	}
	return inbox.Push(notice, atMS), true
}

type AgentInboxSettings interface {
	ReminderIntervalMS() uint64
	InboxEnabled() bool
}
type AgentInboxReminderSession interface {
	SessionIsClosed() bool
	Inbox() *core.SessionInbox
}
type AgentInboxReminderAdmitter interface {
	AdmitInboxReminder(inbox *core.SessionInbox, session AgentInboxReminderSession)
}

func inbox_enabled(settings AgentInboxSettings) bool          { return settings.InboxEnabled() }
func reminder_interval_ms(settings AgentInboxSettings) uint64 { return settings.ReminderIntervalMS() }

// SpawnInboxReminder re-reads policy on both sides of every interval. Closed sessions continue
// polling because the worker can later host another session.
func spawn_inbox_reminder(ctx context.Context, session AgentInboxReminderSession, settings AgentInboxSettings, admitter AgentInboxReminderAdmitter) {
	go func() {
		for {
			interval := reminder_interval_ms(settings)
			wait := interval
			if wait == 0 {
				wait = InboxReminderDisabledPollMS
			}
			timer := time.NewTimer(time.Duration(wait) * time.Millisecond)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return
			case <-timer.C:
			}
			if interval == 0 || reminder_interval_ms(settings) == 0 {
				continue
			}
			if session.SessionIsClosed() {
				continue
			}
			inbox := session.Inbox()
			if inbox == nil || !inbox_enabled(settings) {
				continue
			}
			admitter.AdmitInboxReminder(inbox, session)
		}
	}()
}
