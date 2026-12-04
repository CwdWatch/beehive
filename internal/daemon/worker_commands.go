package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
)

const defaultAgentMessageMaxChars = 4096

// clearedAgentMessageBounceText explains that a queued delivery was removed.
func clearedAgentMessageBounceText(receiver, message string) string {
	const opening = "Your agent message was cleared from "
	const ending = "'s queue before delivery: "
	receiverBudget := defaultAgentMessageMaxChars - len([]rune(opening)) - len([]rune(ending))
	receiverRunes := []rune(receiver)
	if len(receiverRunes) > receiverBudget {
		receiverRunes = receiverRunes[:receiverBudget]
	}
	prefix := opening + string(receiverRunes) + ending
	budget := defaultAgentMessageMaxChars - len([]rune(prefix))
	body := []rune(message)
	if len(body) > budget {
		body = body[:budget]
	}
	return prefix + string(body)
}

// workflowContextCompaction returns the durable compaction record for a workflow rewrite.
func workflowContextCompaction(summary, name string) json.RawMessage {
	value := struct {
		Summary          string `json:"summary"`
		FirstKeptEntryID string `json:"firstKeptEntryId"`
		TokensBefore     int    `json:"tokensBefore"`
		Details          struct {
			ReadFiles     []string `json:"readFiles"`
			ModifiedFiles []string `json:"modifiedFiles"`
		} `json:"details"`
		FromHook           bool   `json:"fromHook"`
		CustomInstructions string `json:"customInstructions"`
	}{Summary: summary, FirstKeptEntryID: "", TokensBefore: 0, FromHook: false, CustomInstructions: fmt.Sprintf("Context rewritten by workflow %s", name)}
	value.Details.ReadFiles = []string{}
	value.Details.ModifiedFiles = []string{}
	encoded, _ := json.Marshal(value)
	return encoded
}

// truncateAgentMessage is shared by notices that must fit the wire character limit.
func truncateAgentMessage(value string, limit int) string {
	runes := []rune(value)
	if len(runes) > limit {
		return strings.Clone(string(runes[:limit]))
	}
	return value
}
