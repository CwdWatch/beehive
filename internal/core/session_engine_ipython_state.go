package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

const IPYTHON_STATE_CUSTOM_TYPE = "ipython_state"
const KERNEL_STATE_LISTING_TIMEOUT_MS = 5000
const noticeMaxListedNames = 200
const noticeMaxListBytes = 4096

// CompactionKernelProbe provides the live namespace view used by the post-compaction notice.
// Implementations return nil when a kernel or namespace listing is unavailable.
type CompactionKernelProbe interface {
	HasRunningKernel() bool
	PruneOversizedVariables(context.Context) []string
	ListNamespaceNames(context.Context) []string
}

func cappedNameList(names []string) string {
	var b strings.Builder
	count := 0
	for _, name := range names {
		if count >= noticeMaxListedNames {
			break
		}
		if count > 0 && b.Len()+2+len(name) > noticeMaxListBytes {
			break
		}
		if count > 0 {
			b.WriteString(", ")
		}
		b.WriteString(name)
		count++
	}
	if omitted := len(names) - count; omitted > 0 {
		fmt.Fprintf(&b, ", +%d more", omitted)
	}
	return b.String()
}

// NoticeContent formats the persisted kernel-state reminder. Nil names mean listing failed.
func NoticeContent(pruned, names []string) string {
	detail := ""
	if names != nil {
		byteCount := 0
		for _, name := range names {
			byteCount += len(name)
		}
		if len(names) > 16 || byteCount+2*maxInt(0, len(names)-1) > 256 {
			detail = fmt.Sprintf(" %d names remain; use dir() to list them.", len(names))
		} else if len(names) > 0 {
			detail = " These names are still defined: " + cappedNameList(names) + "."
		} else {
			detail = " You have not defined any names yet."
		}
	}
	prunedDetail := ""
	if len(pruned) > 0 {
		prunedDetail = " Variables above the per-variable snapshot limit were removed: " + cappedNameList(pruned) + "."
	}
	return "[python-state]\n\nYour Python kernel persisted through compaction; its remaining variables, imports, and helpers are still available." + prunedDetail + detail
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// NoticeMessage creates the hidden durable row.
func NoticeMessage(content string) types.CustomMessage {
	return types.CustomMessage{CustomType: IPYTHON_STATE_CUSTOM_TYPE, Content: types.UserContent{Text: content}, Display: false, Timestamp: uint64(time.Now().UnixMilli()), Rest: types.NewOrderedObject()}
}

// CaptureNoticeContent prunes oversized values and lists names with a bounded deadline.
func CaptureNoticeContent(probe CompactionKernelProbe) *string {
	if probe == nil || !probe.HasRunningKernel() {
		return nil
	}
	pruned := probe.PruneOversizedVariables(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), KERNEL_STATE_LISTING_TIMEOUT_MS*time.Millisecond)
	defer cancel()
	names := probe.ListNamespaceNames(ctx)
	if names == nil && !probe.HasRunningKernel() {
		return nil
	}
	content := NoticeContent(pruned, names)
	return &content
}

// SyncAfterCompaction persists the notice and replaces older copies in the live agent history.
// It returns nil when no kernel is running.
func SyncAfterCompaction(probe CompactionKernelProbe, session *SessionManager, loop *agent.Agent) (*types.CustomMessage, error) {
	content := CaptureNoticeContent(probe)
	if content == nil {
		return nil, nil
	}
	row := NoticeMessage(*content)
	entry, err := makeSessionFileEntry("custom_message", session.nextBase(), row)
	if err != nil {
		return nil, err
	}
	if err = session.appendEntry(entry); err != nil {
		return nil, err
	}
	state := loop.State()
	messages := make([]agent.AgentMessage, 0, len(state.Messages)+1)
	for _, message := range state.Messages {
		if message.RoleName() == "custom" && message.Payload["customType"] == IPYTHON_STATE_CUSTOM_TYPE {
			continue
		}
		messages = append(messages, message)
	}
	notice, ok := SessionMessageToLoop(SessionAgentMessage{Custom: row})
	if !ok {
		return nil, fmt.Errorf("encode post-compaction Python state notice")
	}
	if len(messages) > 0 {
		last := messages[len(messages)-1]
		if last.Assistant != nil && last.Assistant.StopReason == agent.StopReasonError {
			messages = append(messages, agent.AgentMessage{})
			copy(messages[len(messages)-1:], messages[len(messages)-2:])
			messages[len(messages)-2] = notice
		} else {
			messages = append(messages, notice)
		}
	} else {
		messages = append(messages, notice)
	}
	loop.SetMessages(messages)
	return &row, nil
}
