package core

import "encoding/json"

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
	type plain SessionSubagentPolicy
	return json.Marshal(plain(p))
}
