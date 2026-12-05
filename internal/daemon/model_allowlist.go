package daemon

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/telemetry"
	"github.com/csmoke66/beehive/internal/types"
)

type DaemonAllowlistKind uint8

const (
	AllowlistUnrestricted DaemonAllowlistKind = iota
	AllowlistPatterns
	AllowlistSelected
	AllowlistUnreadable
)

// DaemonAllowlist stores the worker's model policy; unreadable policies fail closed.
type DaemonAllowlist struct {
	Kind   DaemonAllowlistKind
	Values []string
	Reason string
}

func SessionModelOverride(models []string, exact bool) DaemonAllowlist {
	if len(models) == 0 {
		return DaemonAllowlist{Kind: AllowlistUnrestricted}
	}
	if exact {
		return DaemonAllowlist{Kind: AllowlistSelected, Values: models}
	}
	return DaemonAllowlist{Kind: AllowlistPatterns, Values: models}
}
func (a DaemonAllowlist) Allows(selector string) bool {
	switch a.Kind {
	case AllowlistUnrestricted:
		return true
	case AllowlistSelected:
		for _, v := range a.Values {
			if v == selector {
				return true
			}
		}
		return false
	case AllowlistPatterns:
		for _, p := range a.Values {
			if modelPatternMatches(selector, p) {
				return true
			}
		}
		return false
	case AllowlistUnreadable:
		return false
	}
	return false
}
func modelPatternMatches(selector, pattern string) bool {
	return core.ModelAllowed(selector, []string{pattern})
}

func (a DaemonAllowlist) AllowsModel(provider, id string) bool {
	if a.Kind == AllowlistUnrestricted {
		return true
	}
	if a.Kind == AllowlistSelected {
		for _, v := range a.Values {
			if v == provider+"/"+id {
				return true
			}
		}
		return false
	}
	return a.Allows(provider + "/" + id)
}

// LoadGlobalModelAllowlist mirrors global-scope settings loading and fails closed on malformed policy data.
func LoadGlobalModelAllowlist(document []byte, readErr error) DaemonAllowlist {
	if readErr != nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: readErr.Error()}
	}
	if document == nil {
		return DaemonAllowlist{Kind: AllowlistUnrestricted}
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(document, &root); err != nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: err.Error()}
	}
	if root == nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: "the global settings document is not a JSON object"}
	}
	raw, exists := root["allowedModels"]
	if !exists || string(raw) == "null" {
		return DaemonAllowlist{Kind: AllowlistUnrestricted}
	}
	var values []json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: "allowedModels is present but is not an array of strings"}
	}
	models := make([]string, 0, len(values))
	for _, item := range values {
		var value string
		if err := json.Unmarshal(item, &value); err != nil {
			return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: "allowedModels is present but is not an array of strings"}
		}
		if value = strings.TrimSpace(value); value != "" {
			models = append(models, value)
		}
	}
	if len(models) == 0 {
		return DaemonAllowlist{Kind: AllowlistUnrestricted}
	}
	return DaemonAllowlist{Kind: AllowlistPatterns, Values: models}
}

// LoadModelAllowlist reads the global allowedModels setting; project settings do not apply.
func LoadModelAllowlist(cwd, agentDir string) DaemonAllowlist {
	storage := core.NewFileSettingsStorage(cwd, agentDir)
	document, err := storage.Read(core.SettingsScopeGlobal)
	if err != nil {
		return LoadGlobalModelAllowlist(nil, err)
	}
	if document == nil {
		return DaemonAllowlist{Kind: AllowlistUnrestricted}
	}
	return LoadGlobalModelAllowlist([]byte(*document), nil)
}

// IntersectModelPolicy applies a closer workflow restriction without widening its parent's policy.
func IntersectModelPolicy(parent DaemonAllowlist, models []string, exact bool) DaemonAllowlist {
	if parent.Kind == AllowlistUnreadable {
		return parent
	}
	if models == nil {
		return parent
	}
	if len(models) == 0 {
		return DaemonAllowlist{Kind: AllowlistSelected, Values: []string{}}
	}
	selected := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if parent.Allows(model) {
			selected = append(selected, model)
			continue
		}
		if !exact && parent.Kind == AllowlistPatterns {
			// Preserve narrower patterns only when their full selector is still admitted.
			for _, allowed := range parent.Values {
				if modelPatternMatches(model, allowed) {
					selected = append(selected, model)
					break
				}
			}
		}
	}
	if !exact && parent.Kind == AllowlistUnrestricted {
		return DaemonAllowlist{Kind: AllowlistPatterns, Values: models}
	}
	return DaemonAllowlist{Kind: AllowlistSelected, Values: selected}
}

// AssertModelAllowed returns a typed refusal for selectors outside a readable policy.
func AssertModelAllowed(allowlist DaemonAllowlist, selector string) error {
	if allowlist.Kind == AllowlistUnreadable {
		return fmt.Errorf("the daemon model allowlist could not be read (%s); refusing to resolve model %q — the daemon fails closed instead of bypassing the configured policy. Check the session override and settings.json.", allowlist.Reason, selector)
	}
	if allowlist.Allows(selector) {
		return nil
	}
	return core.ModelAllowlistRefusal{Selector: selector}
}

// PolicyFor resolves the current session's own model policy and inherited effort.
func PolicyFor(cwd, agentDir string, sessionFile *string, depth uint32, ownModel bool) (DaemonAllowlist, *core.ThinkingLevelSetting, error) {
	return policyForWithGrant(cwd, agentDir, sessionFile, depth, ownModel, core.LoadWorkflowOverride)
}

func policyForWithGrant(cwd, agentDir string, sessionFile *string, depth uint32, ownModel bool, loadGrant func(string) (core.Workflow, error)) (DaemonAllowlist, *core.ThinkingLevelSetting, error) {
	global := LoadModelAllowlist(cwd, agentDir)
	if sessionFile == nil || *sessionFile == "" {
		if depth == 0 {
			return global, nil, nil
		}
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: "sub-agent policy cannot be read without the child's session log"}, nil, fmt.Errorf("sub-agent policy cannot be read without the child's session log")
	}
	if loadGrant == nil {
		loadGrant = core.LoadWorkflowOverride
	}
	var selected []string
	selectedSet := false
	var workflowEffort *core.ThinkingLevelSetting
	useGlobalModels := false
	root, err := core.VisitSessionAncestors(*sessionFile, depth, func(log string, at uint32) error {
		policy, err := core.WorkflowPolicy(log)
		if err != nil || policy == nil {
			return err
		}
		inheritModels := !useGlobalModels
		if policy.OperatorWorkflow != nil {
			grant, err := loadGrant(*policy.OperatorWorkflow)
			if err != nil || !sameWorkflowGrant(policy, &grant) {
				return fmt.Errorf("operator workflow %q model grant no longer matches this run", *policy.OperatorWorkflow)
			}
			useGlobalModels = true
		}
		models := policy.AllowedModels
		if ownModel && at == depth {
			models = []string{policy.RunnerModel}
		} else if policy.Effort != nil {
			if workflowEffort != nil && *workflowEffort != *policy.Effort {
				return fmt.Errorf("conflicting nested workflow effort constraints")
			}
			workflowEffort = policy.Effort
		}
		if !inheritModels || models == nil {
			return nil
		}
		if !selectedSet {
			selected = append([]string(nil), models...)
			selectedSet = true
			return nil
		}
		filtered := make([]string, 0, len(selected))
		for _, model := range selected {
			for _, allowed := range models {
				if model == allowed {
					filtered = append(filtered, model)
					break
				}
			}
		}
		selected = filtered
		return nil
	})
	if err != nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: err.Error()}, nil, err
	}
	policy, err := core.LoadSessionSubagentPolicy(root)
	if err != nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: err.Error()}, nil, err
	}
	allowlist := global
	if !useGlobalModels {
		if policy.AllowedModels != nil {
			allowlist = SessionModelOverride(policy.AllowedModels, policy.ExactModelSelectors)
		}
	}
	if selectedSet && allowlist.Kind != AllowlistUnreadable {
		filtered := make([]string, 0, len(selected))
		for _, model := range selected {
			if allowlist.Allows(model) {
				filtered = append(filtered, model)
			}
		}
		allowlist = DaemonAllowlist{Kind: AllowlistSelected, Values: filtered}
	}
	if workflowEffort != nil && policy.Effort != nil && *workflowEffort != *policy.Effort {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: "workflow effort conflicts with the session's child effort policy"}, nil, fmt.Errorf("workflow effort conflicts with the session's child effort policy")
	}
	if workflowEffort == nil {
		workflowEffort = policy.Effort
	}
	return allowlist, workflowEffort, nil
}

func sameWorkflowGrant(policy *core.WorkflowRunPolicy, grant *core.Workflow) bool {
	if policy == nil || grant == nil || policy.RunnerModel != grant.Model {
		return false
	}
	var allowed []string
	if grant.Subagents != nil {
		allowed = grant.Subagents.AllowedModels
	}
	if (allowed == nil) != (policy.AllowedModels == nil) || len(allowed) != len(policy.AllowedModels) {
		return false
	}
	for i := range allowed {
		if allowed[i] != policy.AllowedModels[i] {
			return false
		}
	}
	return true
}

// ModelRefusalTelemetry applies the same settings gate and client rebinding as Rust.
type ModelRefusalTelemetry struct {
	agentDir      string
	defaultCWD    string
	disabled      bool
	mu            sync.Mutex
	clients       map[string]*telemetry.TelemetryClient
	notedRefusals map[string]struct{}
}

func NewModelRefusalTelemetry(agentDir, defaultCWD string, disabled bool) *ModelRefusalTelemetry {
	return &ModelRefusalTelemetry{agentDir: agentDir, defaultCWD: defaultCWD, disabled: disabled, clients: map[string]*telemetry.TelemetryClient{}, notedRefusals: map[string]struct{}{}}
}

func (t *ModelRefusalTelemetry) Track(name string, properties map[string]any) {
	t.withClient(t.defaultCWD, func(sink core.TelemetryEventSink) { sink.Track(name, properties) })
}

func (t *ModelRefusalTelemetry) noteRefused(surface, selector, cwd string) {
	if t == nil {
		return
	}
	key := surface + "\x00" + selector
	t.withClient(cwd, func(sink core.TelemetryEventSink) {
		t.mu.Lock()
		if _, exists := t.notedRefusals[key]; exists {
			t.mu.Unlock()
			return
		}
		t.notedRefusals[key] = struct{}{}
		t.mu.Unlock()
		provider, modelID, _ := strings.Cut(selector, "/")
		core.TrackModelRefused(sink, surface, provider, modelID)
	})
}

func (t *ModelRefusalTelemetry) notePluginRouter(target *types.Model, cwd string) {
	if t == nil {
		return
	}
	var provider, modelID *string
	if target != nil {
		provider, modelID = &target.Provider, &target.ID
	}
	t.withClient(cwd, func(sink core.TelemetryEventSink) { core.TrackPluginRouterUsed(sink, provider, modelID) })
}

func (t *ModelRefusalTelemetry) withClient(cwd string, record func(core.TelemetryEventSink)) {
	if t == nil || t.disabled || cwd == "" || record == nil {
		return
	}
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, t.agentDir))
	if !core.ResolveTelemetrySwitch(settings.TelemetryEnabledSetting()).Enabled() {
		return
	}
	key := filepath.Clean(cwd)
	t.mu.Lock()
	client := t.clients[key]
	if client == nil {
		installID, err := telemetry.InstallID(t.agentDir)
		if err != nil {
			t.mu.Unlock()
			return
		}
		config := telemetry.NewTelemetryClientConfig(installID)
		config.BaseProperties = telemetry.BaseProperties("worker")
		if telemetryLocalMirror(settings) {
			config.Sinks = []telemetry.TelemetrySink{telemetry.NewFileSink(t.agentDir)}
		}
		config.Enabled = func() bool {
			current := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, t.agentDir))
			return core.ResolveTelemetrySwitch(current.TelemetryEnabledSetting()).Enabled()
		}
		client = telemetry.NewTelemetryClient(config)
		t.clients[key] = client
	}
	t.mu.Unlock()
	record(telemetryEventSink{client: client})
}

func telemetryLocalMirror(settings *core.SettingsManager) bool {
	var data struct {
		Telemetry *struct {
			LocalMirror *bool `json:"localMirror"`
		} `json:"telemetry"`
	}
	if settings == nil {
		return false
	}
	encoded, err := json.Marshal(settings.Settings())
	if err != nil || json.Unmarshal(encoded, &data) != nil {
		return false
	}
	return data.Telemetry == nil || data.Telemetry.LocalMirror == nil || *data.Telemetry.LocalMirror
}

// AssertModelAllowed returns a typed refusal for selectors outside a readable policy.
