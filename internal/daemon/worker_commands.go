package daemon

import (
	"encoding/json"
	"fmt"
)

const defaultAgentMessageMaxChars = 16384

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

// transcriptPage decodes the optional display-transcript page of a command payload.
func transcriptPage(payload json.RawMessage) *TranscriptPage {
	var envelope struct {
		Page json.RawMessage `json:"page"`
	}
	if json.Unmarshal(payload, &envelope) != nil || len(envelope.Page) == 0 {
		return nil
	}
	var page TranscriptPage
	if json.Unmarshal(envelope.Page, &page) != nil {
		return nil
	}
	return &page
}

// ReadsHistory reports whether the requested page can reach an unloaded history prefix.
func (page TranscriptPage) ReadsHistory() bool {
	return page.From != "end" || page.Before != nil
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
