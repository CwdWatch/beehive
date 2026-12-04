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
	return "\n • " + inboxSafeField(sender, 64) + ": " + inboxSafeField(m.Text, func() int {
		if preview {
			return 200
		}
		return -1
	}())
}
func inboxSafeField(s string, limit int) string {
	var b strings.Builder
	for i, r := range s {
		if limit >= 0 && i >= limit {
			b.WriteRune('…')
			break
		}
		if unicode.IsControl(r) || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			fmt.Fprintf(&b, "\\u{%x}", r)
		} else {
			b.WriteRune(r)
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
