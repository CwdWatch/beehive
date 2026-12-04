package core

import "strings"

const recentStateAnchorMaxChars = 2000

// ExtractRecentStateAnchor selects the newest non-empty assistant text in the kept tail.
func ExtractRecentStateAnchor(entries []FileEntry, keptStart, keptEnd int) *string {
	for i := keptEnd - 1; i >= keptStart; i-- {
		msg := messageFromEntry(entries[i])
		if msg == nil || msg.Role != "assistant" {
			continue
		}
		text := strings.TrimSpace(strings.Join(msg.TextBlocks, "\n"))
		if text == "" {
			continue
		}
		r := []rune(text)
		if len(r) > recentStateAnchorMaxChars {
			text = string(r[len(r)-recentStateAnchorMaxChars:])
		}
		return &text
	}
	return nil
}
