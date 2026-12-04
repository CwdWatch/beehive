package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// SessionSubagentPolicy is the durable child-model policy for one root session.
type SessionSubagentPolicy struct {
	AllowedModels       []string              `json:"allowedModels,omitempty"`
	ExactModelSelectors bool                  `json:"exactModelSelectors,omitempty"`
	Effort              *ThinkingLevelSetting `json:"effort,omitempty"`
}

// WorkflowRunPolicy is the immutable policy snapshot for a workflow run.
type WorkflowRunPolicy struct {
	RunnerModel      string                `json:"runnerModel"`
	AllowedModels    []string              `json:"allowedModels"`
	Effort           *ThinkingLevelSetting `json:"effort"`
	OperatorWorkflow *string               `json:"operatorWorkflow,omitempty"`
}

func (p SessionSubagentPolicy) MarshalJSON() ([]byte, error) {
	type wire struct {
		AllowedModels       *[]string             `json:"allowedModels,omitempty"`
		ExactModelSelectors bool                  `json:"exactModelSelectors,omitempty"`
		Effort              *ThinkingLevelSetting `json:"effort,omitempty"`
	}
	var allowed *[]string
	if p.AllowedModels != nil {
		allowed = &p.AllowedModels
	}
	return json.Marshal(wire{allowed, p.ExactModelSelectors, p.Effort})
}

func (p *SessionSubagentPolicy) UnmarshalJSON(data []byte) error {
	var wire struct {
		AllowedModels       []string              `json:"allowedModels"`
		ExactModelSelectors bool                  `json:"exactModelSelectors"`
		Effort              *ThinkingLevelSetting `json:"effort"`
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
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, required := range []string{"runnerModel", "allowedModels", "effort"} {
		if _, ok := fields[required]; !ok {
			return fmt.Errorf("missing required workflow policy field %q", required)
		}
	}
	*p = WorkflowRunPolicy(value)
	return nil
}

func sessionArtifactDirForLog(log string) (string, error) {
	if filepath.Base(log) == "." || filepath.Dir(log) == log {
		return "", fmt.Errorf("session log has no artifact directory")
	}
	parent := filepath.Dir(filepath.Dir(log))
	if parent == "." && !filepath.IsAbs(log) {
		parent = ""
	}
	return filepath.Join(parent, "session-artifacts", strings.TrimSuffix(filepath.Base(log), filepath.Ext(log))), nil
}

func policyFile(log string) (string, error) {
	dir, err := sessionArtifactDirForLog(log)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "subagent-policy.json"), nil
}

func workflowPolicyFile(log string) (string, error) {
	dir, err := sessionArtifactDirForLog(log)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "workflow-policy.json"), nil
}

func acquirePolicyLock(file string) (*LockDir, error) {
	deadline := time.Now().Add(30 * time.Second)
	for {
		lock, err := AcquireLockDir(file, 30*time.Second)
		if err == nil {
			return lock, nil
		}
		if !os.IsExist(err) || time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// SetWorkflowPolicy persists a workflow policy once, before its worker starts.
func SetWorkflowPolicy(log string, policy WorkflowRunPolicy) error {
	file, err := workflowPolicyFile(log)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	lock, err := acquirePolicyLock(file)
	if err != nil {
		return err
	}
	defer lock.Release()
	if _, err = os.Stat(file); err == nil {
		return fmt.Errorf("workflow policy is already set")
	} else if !os.IsNotExist(err) {
		return err
	}
	data, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	return AtomicWrite(file, data)
}

// WorkflowPolicy loads the immutable policy snapshot, if present.
func WorkflowPolicy(log string) (*WorkflowRunPolicy, error) {
	file, err := workflowPolicyFile(log)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	var policy WorkflowRunPolicy
	if err = json.Unmarshal(data, &policy); err != nil {
		return nil, fmt.Errorf("invalid workflow policy at %s: %w", file, err)
	}
	return &policy, nil
}

func validatePolicyModels(models []string, exact bool) error {
	for _, model := range models {
		if exact {
			provider, id, ok := strings.Cut(model, "/")
			if !ok || provider == "" || id == "" {
				return fmt.Errorf("invalid qualified sub-agent model selector '%s'", model)
			}
			continue
		}
		if strings.TrimSpace(model) == "" {
			return fmt.Errorf("empty sub-agent model pattern")
		}
		if strings.ContainsAny(model, "*?[") {
			if _, err := path.Match(model, ""); err != nil {
				return fmt.Errorf("invalid sub-agent model pattern '%s': %w", model, err)
			}
		}
	}
	return nil
}

func readSubagentPolicy(file string) (SessionSubagentPolicy, error) {
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return SessionSubagentPolicy{}, nil
	}
	if err != nil {
		return SessionSubagentPolicy{}, fmt.Errorf("read %s: %w", file, err)
	}
	var policy SessionSubagentPolicy
	if err = json.Unmarshal(data, &policy); err != nil {
		return SessionSubagentPolicy{}, fmt.Errorf("invalid sub-agent policy at %s: %w", file, err)
	}
	if err = validatePolicyModels(policy.AllowedModels, policy.ExactModelSelectors); err != nil {
		return SessionSubagentPolicy{}, err
	}
	return policy, nil
}

// LoadSessionSubagentPolicy reads the current policy; absence inherits defaults.
func LoadSessionSubagentPolicy(log string) (SessionSubagentPolicy, error) {
	file, err := policyFile(log)
	if err != nil {
		return SessionSubagentPolicy{}, err
	}
	return readSubagentPolicy(file)
}

func updateSubagentPolicy(log string, change func(*SessionSubagentPolicy)) (SessionSubagentPolicy, error) {
	file, err := policyFile(log)
	if err != nil {
		return SessionSubagentPolicy{}, err
	}
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return SessionSubagentPolicy{}, err
	}
	lock, err := acquirePolicyLock(file)
	if err != nil {
		return SessionSubagentPolicy{}, err
	}
	defer lock.Release()
	policy, err := readSubagentPolicy(file)
	if err != nil {
		return SessionSubagentPolicy{}, err
	}
	change(&policy)
	data, err := json.MarshalIndent(policy, "", "  ")
	if err != nil {
		return SessionSubagentPolicy{}, err
	}
	if err = AtomicWrite(file, data); err != nil {
		return SessionSubagentPolicy{}, err
	}
	return policy, nil
}

// SetSubagentModels changes the legacy pattern-based model allowlist.
func SetSubagentModels(log string, models []string) (SessionSubagentPolicy, error) {
	if err := validatePolicyModels(models, false); err != nil {
		return SessionSubagentPolicy{}, err
	}
	return updateSubagentPolicy(log, func(policy *SessionSubagentPolicy) { policy.AllowedModels = models; policy.ExactModelSelectors = false })
}

// SetSubagentModelSelectors changes the exact qualified model selectors.
func SetSubagentModelSelectors(log string, models []string) (SessionSubagentPolicy, error) {
	if err := validatePolicyModels(models, true); err != nil {
		return SessionSubagentPolicy{}, err
	}
	return updateSubagentPolicy(log, func(policy *SessionSubagentPolicy) {
		policy.ExactModelSelectors = len(models) != 0
		policy.AllowedModels = models
	})
}

// SetSubagentEffort changes the effort override without changing model policy.
func SetSubagentEffort(log string, effort *ThinkingLevelSetting) (SessionSubagentPolicy, error) {
	return updateSubagentPolicy(log, func(policy *SessionSubagentPolicy) { policy.Effort = effort })
}

// VisitSessionAncestors walks parent session logs from the child up to its root.
func VisitSessionAncestors(log string, depth uint32, visit func(string, uint32) error) (string, error) {
	current := log
	for expected := depth; expected > 0; expected-- {
		if visit != nil {
			if err := visit(current, expected); err != nil {
				return "", err
			}
		}
		header, ok := ReadSessionHeader(current)
		if !ok {
			return "", fmt.Errorf("cannot read sub-agent ancestry at %s", current)
		}
		if header.RLMDepth == nil || *header.RLMDepth != uint64(expected) {
			return "", fmt.Errorf("inconsistent sub-agent ancestry at %s", current)
		}
		if header.ParentSession == nil {
			return "", fmt.Errorf("sub-agent has no parent session log")
		}
		current = *header.ParentSession
	}
	return current, nil
}

// OwnerSessionLog resolves the root session that owns a descendant's policy.
func OwnerSessionLog(log string, depth uint32) (string, error) {
	return VisitSessionAncestors(log, depth, nil)
}
