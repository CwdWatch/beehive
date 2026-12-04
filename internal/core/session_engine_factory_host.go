package core

import (
	"fmt"
	"strings"
)

// FactoryHostConfig captures the session facts used by factory model preflight.
type FactoryHostConfig struct {
	AgentDir, GlobalHarnessDir string
	LocalHarnessDir            *string
	Group                      any
	SessionModel               any
	AllowedModels              []string
}

// FactoryHost bridges daemon factory activity requests to the kernel.
type FactoryHost struct{ Config FactoryHostConfig }

// FactoryActivityRequest is a validated factory activity command.
type FactoryActivityRequest struct {
	Action        string
	RunID, SpecID *string
	TimeoutMS     *uint64
}

// ParseFactoryActivityRequest validates the action and its required IDs.
func ParseFactoryActivityRequest(action string, runID, specID *string, timeoutMS *uint64) (FactoryActivityRequest, error) {
	valid := map[string]bool{"graph": true, "status": true, "watch": true, "run": true, "stop": true, "resume": true}
	if !valid[action] {
		return FactoryActivityRequest{}, fmt.Errorf("unknown factory activity action")
	}
	if action == "run" && (specID == nil || strings.TrimSpace(*specID) == "") {
		return FactoryActivityRequest{}, fmt.Errorf("factory activity run requires specId")
	}
	if action != "graph" && action != "run" && (runID == nil || strings.TrimSpace(*runID) == "") {
		return FactoryActivityRequest{}, fmt.Errorf("factory activity %s requires runId", action)
	}
	if action == "watch" && timeoutMS != nil && *timeoutMS > 30000 {
		return FactoryActivityRequest{}, fmt.Errorf("factory activity watch timeout exceeds limit")
	}
	return FactoryActivityRequest{Action: action, RunID: runID, SpecID: specID, TimeoutMS: timeoutMS}, nil
}
