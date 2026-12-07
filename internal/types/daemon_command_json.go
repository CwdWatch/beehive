package types

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func requiredCommandString(obj map[string]json.RawMessage, key string) (string, error) {
	raw, ok := obj[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", fmt.Errorf("missing required field %s", key)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return value, nil
}

func (v *SessionPromptSegment) UnmarshalJSON(raw []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return err
	}
	if obj == nil {
		return fmt.Errorf("expected prompt segment object")
	}
	var value SessionPromptSegment
	var err error
	if value.Name, err = requiredCommandString(obj, "name"); err != nil {
		return err
	}
	if value.Body, err = requiredCommandString(obj, "body"); err != nil {
		return err
	}
	state, err := requiredCommandString(obj, "state")
	if err != nil {
		return err
	}
	value.State = PromptSegmentState(state)
	switch value.State {
	case PromptSegmentStateDefault, PromptSegmentStateModified, PromptSegmentStateRemoved, PromptSegmentStateAdded:
	default:
		return fmt.Errorf("unknown prompt segment state %q", state)
	}
	*v = value
	return nil
}
func (v SessionPromptSegment) MarshalJSON() ([]byte, error) {
	switch v.State {
	case PromptSegmentStateDefault, PromptSegmentStateModified, PromptSegmentStateRemoved, PromptSegmentStateAdded:
	default:
		return nil, fmt.Errorf("unknown prompt segment state %q", v.State)
	}
	type alias SessionPromptSegment
	return json.Marshal(alias(v))
}

func (v *PromptSegmentEdit) UnmarshalJSON(raw []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return err
	}
	if obj == nil {
		return fmt.Errorf("expected prompt segment edit object")
	}
	op, err := requiredCommandString(obj, "op")
	if err != nil {
		return err
	}
	name, err := requiredCommandString(obj, "name")
	if err != nil {
		return err
	}
	var body string
	switch op {
	case "add", "replace":
		body, err = requiredCommandString(obj, "body")
		if err != nil {
			return err
		}
	case "remove", "reset":
	default:
		return fmt.Errorf("unknown prompt segment operation %q", op)
	}
	*v = PromptSegmentEdit{Op: op, Name: name, Body: body}
	return nil
}
func (v PromptSegmentEdit) MarshalJSON() ([]byte, error) {
	switch v.Op {
	case "add", "replace":
		return json.Marshal(struct {
			Op   string `json:"op"`
			Name string `json:"name"`
			Body string `json:"body"`
		}{v.Op, v.Name, v.Body})
	case "remove", "reset":
		return json.Marshal(struct {
			Op   string `json:"op"`
			Name string `json:"name"`
		}{v.Op, v.Name})
	default:
		return nil, fmt.Errorf("unknown prompt segment operation %q", v.Op)
	}
}

func (v *TranscriptPage) UnmarshalJSON(raw []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return err
	}
	if obj == nil {
		return fmt.Errorf("expected transcript page object")
	}
	from, err := requiredCommandString(obj, "from")
	if err != nil {
		return err
	}
	limit, ok := obj["limit"]
	if !ok || bytes.Equal(bytes.TrimSpace(limit), []byte("null")) {
		return fmt.Errorf("transcript page missing limit")
	}
	var page TranscriptPage
	if err = json.Unmarshal(limit, &page.Limit); err != nil {
		return err
	}
	switch from {
	case "end":
		if raw, ok := obj["before"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			var s string
			if err = json.Unmarshal(raw, &s); err != nil {
				return err
			}
			page.Before = &s
		}
	case "start":
		for key, dst := range map[string]**string{"after": &page.After, "until": &page.Until} {
			if raw, ok := obj[key]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				var s string
				if err = json.Unmarshal(raw, &s); err != nil {
					return err
				}
				*dst = &s
			}
		}
	default:
		return fmt.Errorf("unknown transcript page tag %q", from)
	}
	page.From = from
	*v = page
	return nil
}
func (v TranscriptPage) MarshalJSON() ([]byte, error) {
	switch v.From {
	case "end":
		return json.Marshal(struct {
			From   string  `json:"from"`
			Before *string `json:"before,omitempty"`
			Limit  uint64  `json:"limit"`
		}{v.From, v.Before, v.Limit})
	case "start":
		return json.Marshal(struct {
			From  string  `json:"from"`
			After *string `json:"after,omitempty"`
			Until *string `json:"until,omitempty"`
			Limit uint64  `json:"limit"`
		}{v.From, v.After, v.Until, v.Limit})
	default:
		return nil, fmt.Errorf("unknown transcript page tag %q", v.From)
	}
}
func (v TranscriptPage) ReadsHistory() bool { return v.From != "end" || v.Before != nil }
