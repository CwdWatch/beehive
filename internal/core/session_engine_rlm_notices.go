package core

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
)

const (
	RlmChildFailureCustomType        = "rlm_child_failure"
	RlmChildTerminalNoticeCustomType = "rlm_child_terminal_notice"
)

type RlmChildTerminalNoticeKind uint8

const (
	RlmChildCancelled RlmChildTerminalNoticeKind = iota
	RlmChildCompletedWithoutReply
)

type RlmChildTerminalNotice struct {
	Kind                     RlmChildTerminalNoticeKind
	ChildID                  string
	SessionName              string
	Reason                   *string
	LastAssistantTextPreview *string
}

func CreateRlmChildTerminalNotice(notice RlmChildTerminalNotice, timestamp uint64) types.CustomMessage {
	name := SanitizeMessageHeaderValue(notice.SessionName)
	var content, kind string
	details := map[string]any{"childId": notice.ChildID, "sessionName": notice.SessionName}
	switch notice.Kind {
	case RlmChildCancelled:
		kind = "cancelled"
		content = fmt.Sprintf("[child-exited: cancelled child:%s]", name)
		if notice.Reason != nil {
			details["reason"] = notice.Reason
		} else {
			details["reason"] = nil
		}
		if notice.Reason != nil && *notice.Reason != "" {
			content += "\n\n" + *notice.Reason
		}
	case RlmChildCompletedWithoutReply:
		kind = "completed_without_reply"
		content = fmt.Sprintf("[child-exited: no-reply child:%s]", name)
		if notice.LastAssistantTextPreview != nil {
			details["lastAssistantTextPreview"] = notice.LastAssistantTextPreview
		} else {
			details["lastAssistantTextPreview"] = nil
		}
		if notice.LastAssistantTextPreview != nil && *notice.LastAssistantTextPreview != "" {
			content += "\n\nLast assistant text: " + *notice.LastAssistantTextPreview
		}
	}
	details["kind"] = kind
	raw, _ := json.Marshal(details)
	return types.CustomMessage{CustomType: RlmChildTerminalNoticeCustomType, Content: types.UserContent{Text: content}, Display: true, Timestamp: timestamp, Rest: func() types.OrderedObject { o := types.NewOrderedObject(); o.Set("details", raw); return o }()}
}

func CreateRlmChildFailureMessage(childID, sessionName, failure string, timestamp uint64) types.CustomMessage {
	name := SanitizeMessageHeaderValue(sessionName)
	details, _ := json.Marshal(map[string]string{"childId": childID, "sessionName": sessionName, "error": failure})
	return types.CustomMessage{CustomType: RlmChildFailureCustomType, Content: types.UserContent{Text: fmt.Sprintf("[child-failed child:%s]\n\n%s", name, failure)}, Display: true, Timestamp: timestamp, Rest: func() types.OrderedObject { o := types.NewOrderedObject(); o.Set("details", details); return o }()}
}
