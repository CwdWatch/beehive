package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type OnboardingState struct {
	Completed bool   `json:"completed"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model,omitempty"`
}

func LoadOnboardingState(agentDir string) OnboardingState {
	b, e := os.ReadFile(filepath.Join(agentDir, "onboarding.json"))
	if e != nil {
		return OnboardingState{}
	}
	var s OnboardingState
	_ = json.Unmarshal(b, &s)
	return s
}
func SaveOnboardingState(agentDir string, s OnboardingState) error {
	if e := os.MkdirAll(agentDir, 0700); e != nil {
		return e
	}
	b, e := json.MarshalIndent(s, "", "  ")
	if e != nil {
		return e
	}
	return os.WriteFile(filepath.Join(agentDir, "onboarding.json"), b, 0600)
}
