package core

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// SessionSubagentPolicy is the durable child-model policy for one root session.
type SessionSubagentPolicy struct {
	AllowedModels       []string `json:"allowedModels,omitempty"`
	ExactModelSelectors bool     `json:"exactModelSelectors,omitempty"`
	Effort              *string  `json:"effort,omitempty"`
}

// WorkflowRunPolicy is the immutable policy snapshot for a workflow run.
type WorkflowRunPolicy struct {
	RunnerModel      string   `json:"runnerModel"`
	AllowedModels    []string `json:"allowedModels"`
	Effort           *string  `json:"effort"`
	OperatorWorkflow *string  `json:"operatorWorkflow,omitempty"`
}

func (p SessionSubagentPolicy) MarshalJSON() ([]byte, error) {
	type wire struct {
		AllowedModels       *[]string `json:"allowedModels,omitempty"`
		ExactModelSelectors bool      `json:"exactModelSelectors,omitempty"`
		Effort              *string   `json:"effort,omitempty"`
	}
	var allowed *[]string
	if p.AllowedModels != nil {
		allowed = &p.AllowedModels
	}
	return json.Marshal(wire{allowed, p.ExactModelSelectors, p.Effort})
}

func (p *SessionSubagentPolicy) UnmarshalJSON(data []byte) error {
	var wire struct {
		AllowedModels       []string `json:"allowedModels"`
		ExactModelSelectors bool     `json:"exactModelSelectors"`
		Effort              *string  `json:"effort"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*p = SessionSubagentPolicy{AllowedModels: wire.AllowedModels, ExactModelSelectors: wire.ExactModelSelectors, Effort: wire.Effort}
	if raw, present := fields["allowedModels"]; present && string(raw) == "[]" {
		p.AllowedModels = []string{}
	}
	return nil
}

func (p *WorkflowRunPolicy) UnmarshalJSON(data []byte) error {
	type plain WorkflowRunPolicy
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var value plain
	if err := decoder.Decode(&value); err != nil {
		return fmt.Errorf("decode workflow policy: %w", err)
	}
	*p = WorkflowRunPolicy(value)
	return nil
}
