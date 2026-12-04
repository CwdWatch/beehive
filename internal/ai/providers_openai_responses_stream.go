package ai

import (
	"encoding/json"
	"fmt"
)

type ResponsesStreamEvent struct {
	Type         string         `json:"type"`
	OutputIndex  *int           `json:"output_index,omitempty"`
	ContentIndex *int           `json:"content_index,omitempty"`
	Delta        string         `json:"delta,omitempty"`
	Item         map[string]any `json:"item,omitempty"`
	Response     map[string]any `json:"response,omitempty"`
}
type ResponsesStreamState struct {
	ResponseID  string
	Events      []map[string]any
	OutputItems map[int]map[string]any
	Terminal    bool
	Failure     string
}

func NewResponsesStreamState() *ResponsesStreamState {
	return &ResponsesStreamState{OutputItems: map[int]map[string]any{}}
}
func (s *ResponsesStreamState) HandleResponsesEvent(event map[string]any) error {
	typ, _ := event["type"].(string)
	if typ == "" {
		return fmt.Errorf("Responses event is missing type")
	}
	s.Events = append(s.Events, event)
	switch typ {
	case "response.created":
		if resp, ok := event["response"].(map[string]any); ok {
			if id, ok := resp["id"].(string); ok {
				s.ResponseID = id
			}
		}
	case "response.output_item.added", "response.output_item.done":
		idx, ok := event["output_index"].(float64)
		item, _ := event["item"].(map[string]any)
		if ok && item != nil {
			s.OutputItems[int(idx)] = item
		}
	case "response.completed", "response.done":
		s.Terminal = true
	case "response.failed", "response.incomplete", "error":
		s.Terminal = true
		s.Failure = responsesFailureMessage(event)
	}
	return nil
}
func responsesFailureMessage(event map[string]any) string {
	if resp, ok := event["response"].(map[string]any); ok {
		if errObj, ok := resp["error"].(map[string]any); ok {
			if msg, ok := errObj["message"].(string); ok && msg != "" {
				return msg
			}
		}
	}
	if errObj, ok := event["error"].(map[string]any); ok {
		if msg, ok := errObj["message"].(string); ok && msg != "" {
			return msg
		}
	}
	if msg, ok := event["message"].(string); ok && msg != "" {
		return msg
	}
	return "OpenAI Responses request failed"
}
func (s *ResponsesStreamState) ConsumeJSON(data []byte) error {
	var event map[string]any
	if err := json.Unmarshal(data, &event); err != nil {
		return fmt.Errorf("invalid Responses event: %w", err)
	}
	return s.HandleResponsesEvent(event)
}
