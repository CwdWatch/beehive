package core

import (
	"fmt"
	"strings"
	"unicode"
)

func AppendInboxPriorityDetails(text string, messages []InboxMessage) string {
	var b strings.Builder
	b.WriteString(text)
	shown, omitted := 0, 0
	for _, m := range messages {
		switch m.Priority() {
		case InboxPriorityMedium:
			if shown < 5 {
				b.WriteString(inboxDetail(m, true))
				shown++
			} else {
				omitted++
			}
		case InboxPriorityHigh:
			b.WriteString(inboxDetail(m, false))
		}
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "\n … %d more medium-priority unread", omitted)
	}
	return b.String()
}
func inboxDetail(m InboxMessage, preview bool) string {
	sender := m.Class
	if m.Sender != nil {
		sender = *m.Sender
	}
	text := inboxSafeField(m.Text, -1)
	if preview {
		if cut := inboxSafeField(m.Text, 200); cut != text {
			text = cut + inboxTruncatedHint
		}
	}
	return "\n • " + inboxSafeField(sender, 64) + ": " + text
}

const inboxTruncatedHint = " (cut off: rlm.inbox.read() for the full text)"
func inboxSafeField(s string, limit int) string {
	var b strings.Builder
	i := 0
	for _, r := range s {
		if limit >= 0 && i >= limit {
			b.WriteRune('…')
			break
		}
		i++
		switch r {
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if unicode.IsControl(r) || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
				fmt.Fprintf(&b, "\\u{%x}", r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}
func EffectiveInboxPriority(messages []InboxMessage) InboxPriority {
	p := InboxPriorityLow
	for _, m := range messages {
		if m.Priority() > p {
			p = m.Priority()
		}
	}
	return p
}
func UnreadInboxReminder(messages []InboxMessage) (InboxPriority, string, bool) {
	p := EffectiveInboxPriority(messages)
	if len(messages) == 0 || p == InboxPriorityLow {
		return 0, "", false
	}
	text := AppendInboxPriorityDetails(ReminderNotice(len(messages)), messages)
	return p, text, true
}
func FullInboxMessageText(messages []InboxMessage) string {
	var b strings.Builder
	for _, m := range messages {
		b.WriteString(inboxDetail(m, false))
	}
	return b.String()
}

// DeliverFullMailbox transfers the complete waiting batch only after acceptance.
func (s *SessionInbox) DeliverFullMailbox(accept func(string, []InboxMessage) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, m := range s.state.Messages {
		if m.Class == InboxClassAgentMessage {
			n++
		}
	}
	if n < DefaultAgentMessageMaxPendingPerSession {
		return false
	}
	text := fmt.Sprintf("[inbox full] Delivering all %d waiting messages directly:", len(s.state.Messages)) + FullInboxMessageText(s.state.Messages)
	if !accept(text, append([]InboxMessage(nil), s.state.Messages...)) {
		return false
	}
	s.state.Messages = nil
	return true
}

// DeliverHighMessages transfers and selectively acknowledges urgent messages.
func (s *SessionInbox) DeliverHighMessages(accept func(string, []InboxMessage) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	high := []InboxMessage{}
	for _, m := range s.state.Messages {
		if m.Priority() == InboxPriorityHigh {
			high = append(high, m)
		}
	}
	if len(high) == 0 {
		return false
	}
	if !accept(fmt.Sprintf("[inbox high] Delivering %d high-priority messages directly:", len(high))+FullInboxMessageText(high), high) {
		return false
	}
	ids := []string{}
	for _, m := range high {
		ids = append(ids, m.ID)
	}
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	keep := s.state.Messages[:0]
	for _, m := range s.state.Messages {
		if !set[m.ID] {
			keep = append(keep, m)
		}
	}
	s.state.Messages = keep
	return true
}
